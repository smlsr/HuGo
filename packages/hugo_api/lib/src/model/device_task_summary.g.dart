// GENERATED CODE - DO NOT MODIFY BY HAND

part of 'device_task_summary.dart';

// **************************************************************************
// CopyWithGenerator
// **************************************************************************

abstract class _$DeviceTaskSummaryCWProxy {
  DeviceTaskSummary id(String id);

  DeviceTaskSummary botId(String botId);

  DeviceTaskSummary botName(String botName);

  DeviceTaskSummary taskName(String taskName);

  DeviceTaskSummary status(DeviceTaskSummaryStatusEnum status);

  DeviceTaskSummary startedAt(DateTime startedAt);

  DeviceTaskSummary completedAt(DateTime? completedAt);

  DeviceTaskSummary costCents(int costCents);

  DeviceTaskSummary tokens(int tokens);

  DeviceTaskSummary createdByDisplayName(String? createdByDisplayName);

  DeviceTaskSummary createdByEmail(String? createdByEmail);

  /// This function **does support** nullification of nullable fields. All `null` values passed to `non-nullable` fields will be ignored. You can also use `DeviceTaskSummary(...).copyWith.fieldName(...)` to override fields one at a time with nullification support.
  ///
  /// Usage
  /// ```dart
  /// DeviceTaskSummary(...).copyWith(id: 12, name: "My name")
  /// ````
  DeviceTaskSummary call({
    String id,
    String botId,
    String botName,
    String taskName,
    DeviceTaskSummaryStatusEnum status,
    DateTime startedAt,
    DateTime? completedAt,
    int costCents,
    int tokens,
    String? createdByDisplayName,
    String? createdByEmail,
  });
}

/// Proxy class for `copyWith` functionality. This is a callable class and can be used as follows: `instanceOfDeviceTaskSummary.copyWith(...)`. Additionally contains functions for specific fields e.g. `instanceOfDeviceTaskSummary.copyWith.fieldName(...)`
class _$DeviceTaskSummaryCWProxyImpl implements _$DeviceTaskSummaryCWProxy {
  const _$DeviceTaskSummaryCWProxyImpl(this._value);

  final DeviceTaskSummary _value;

  @override
  DeviceTaskSummary id(String id) => this(id: id);

  @override
  DeviceTaskSummary botId(String botId) => this(botId: botId);

  @override
  DeviceTaskSummary botName(String botName) => this(botName: botName);

  @override
  DeviceTaskSummary taskName(String taskName) => this(taskName: taskName);

  @override
  DeviceTaskSummary status(DeviceTaskSummaryStatusEnum status) =>
      this(status: status);

  @override
  DeviceTaskSummary startedAt(DateTime startedAt) => this(startedAt: startedAt);

  @override
  DeviceTaskSummary completedAt(DateTime? completedAt) =>
      this(completedAt: completedAt);

  @override
  DeviceTaskSummary costCents(int costCents) => this(costCents: costCents);

  @override
  DeviceTaskSummary tokens(int tokens) => this(tokens: tokens);

  @override
  DeviceTaskSummary createdByDisplayName(String? createdByDisplayName) =>
      this(createdByDisplayName: createdByDisplayName);

  @override
  DeviceTaskSummary createdByEmail(String? createdByEmail) =>
      this(createdByEmail: createdByEmail);

  @override
  /// This function **does support** nullification of nullable fields. All `null` values passed to `non-nullable` fields will be ignored. You can also use `DeviceTaskSummary(...).copyWith.fieldName(...)` to override fields one at a time with nullification support.
  ///
  /// Usage
  /// ```dart
  /// DeviceTaskSummary(...).copyWith(id: 12, name: "My name")
  /// ````
  DeviceTaskSummary call({
    Object? id = const $CopyWithPlaceholder(),
    Object? botId = const $CopyWithPlaceholder(),
    Object? botName = const $CopyWithPlaceholder(),
    Object? taskName = const $CopyWithPlaceholder(),
    Object? status = const $CopyWithPlaceholder(),
    Object? startedAt = const $CopyWithPlaceholder(),
    Object? completedAt = const $CopyWithPlaceholder(),
    Object? costCents = const $CopyWithPlaceholder(),
    Object? tokens = const $CopyWithPlaceholder(),
    Object? createdByDisplayName = const $CopyWithPlaceholder(),
    Object? createdByEmail = const $CopyWithPlaceholder(),
  }) {
    return DeviceTaskSummary(
      id: id == const $CopyWithPlaceholder()
          ? _value.id
          // ignore: cast_nullable_to_non_nullable
          : id as String,
      botId: botId == const $CopyWithPlaceholder()
          ? _value.botId
          // ignore: cast_nullable_to_non_nullable
          : botId as String,
      botName: botName == const $CopyWithPlaceholder()
          ? _value.botName
          // ignore: cast_nullable_to_non_nullable
          : botName as String,
      taskName: taskName == const $CopyWithPlaceholder()
          ? _value.taskName
          // ignore: cast_nullable_to_non_nullable
          : taskName as String,
      status: status == const $CopyWithPlaceholder()
          ? _value.status
          // ignore: cast_nullable_to_non_nullable
          : status as DeviceTaskSummaryStatusEnum,
      startedAt: startedAt == const $CopyWithPlaceholder()
          ? _value.startedAt
          // ignore: cast_nullable_to_non_nullable
          : startedAt as DateTime,
      completedAt: completedAt == const $CopyWithPlaceholder()
          ? _value.completedAt
          // ignore: cast_nullable_to_non_nullable
          : completedAt as DateTime?,
      costCents: costCents == const $CopyWithPlaceholder()
          ? _value.costCents
          // ignore: cast_nullable_to_non_nullable
          : costCents as int,
      tokens: tokens == const $CopyWithPlaceholder()
          ? _value.tokens
          // ignore: cast_nullable_to_non_nullable
          : tokens as int,
      createdByDisplayName: createdByDisplayName == const $CopyWithPlaceholder()
          ? _value.createdByDisplayName
          // ignore: cast_nullable_to_non_nullable
          : createdByDisplayName as String?,
      createdByEmail: createdByEmail == const $CopyWithPlaceholder()
          ? _value.createdByEmail
          // ignore: cast_nullable_to_non_nullable
          : createdByEmail as String?,
    );
  }
}

extension $DeviceTaskSummaryCopyWith on DeviceTaskSummary {
  /// Returns a callable class that can be used as follows: `instanceOfDeviceTaskSummary.copyWith(...)` or like so:`instanceOfDeviceTaskSummary.copyWith.fieldName(...)`.
  // ignore: library_private_types_in_public_api
  _$DeviceTaskSummaryCWProxy get copyWith =>
      _$DeviceTaskSummaryCWProxyImpl(this);
}

// **************************************************************************
// JsonSerializableGenerator
// **************************************************************************

DeviceTaskSummary _$DeviceTaskSummaryFromJson(Map<String, dynamic> json) =>
    $checkedCreate(
      'DeviceTaskSummary',
      json,
      ($checkedConvert) {
        $checkKeys(
          json,
          requiredKeys: const [
            'id',
            'bot_id',
            'bot_name',
            'task_name',
            'status',
            'started_at',
            'cost_cents',
            'tokens',
          ],
        );
        final val = DeviceTaskSummary(
          id: $checkedConvert('id', (v) => v as String),
          botId: $checkedConvert('bot_id', (v) => v as String),
          botName: $checkedConvert('bot_name', (v) => v as String),
          taskName: $checkedConvert('task_name', (v) => v as String),
          status: $checkedConvert(
            'status',
            (v) => $enumDecode(_$DeviceTaskSummaryStatusEnumEnumMap, v),
          ),
          startedAt: $checkedConvert(
            'started_at',
            (v) => DateTime.parse(v as String),
          ),
          completedAt: $checkedConvert(
            'completed_at',
            (v) => v == null ? null : DateTime.parse(v as String),
          ),
          costCents: $checkedConvert('cost_cents', (v) => (v as num).toInt()),
          tokens: $checkedConvert('tokens', (v) => (v as num).toInt()),
          createdByDisplayName: $checkedConvert(
            'created_by_display_name',
            (v) => v as String?,
          ),
          createdByEmail: $checkedConvert(
            'created_by_email',
            (v) => v as String?,
          ),
        );
        return val;
      },
      fieldKeyMap: const {
        'botId': 'bot_id',
        'botName': 'bot_name',
        'taskName': 'task_name',
        'startedAt': 'started_at',
        'completedAt': 'completed_at',
        'costCents': 'cost_cents',
        'createdByDisplayName': 'created_by_display_name',
        'createdByEmail': 'created_by_email',
      },
    );

Map<String, dynamic> _$DeviceTaskSummaryToJson(DeviceTaskSummary instance) =>
    <String, dynamic>{
      'id': instance.id,
      'bot_id': instance.botId,
      'bot_name': instance.botName,
      'task_name': instance.taskName,
      'status': _$DeviceTaskSummaryStatusEnumEnumMap[instance.status]!,
      'started_at': instance.startedAt.toIso8601String(),
      'completed_at': ?instance.completedAt?.toIso8601String(),
      'cost_cents': instance.costCents,
      'tokens': instance.tokens,
      'created_by_display_name': ?instance.createdByDisplayName,
      'created_by_email': ?instance.createdByEmail,
    };

const _$DeviceTaskSummaryStatusEnumEnumMap = {
  DeviceTaskSummaryStatusEnum.queued: 'queued',
  DeviceTaskSummaryStatusEnum.running: 'running',
  DeviceTaskSummaryStatusEnum.waitingApproval: 'waiting_approval',
  DeviceTaskSummaryStatusEnum.succeeded: 'succeeded',
  DeviceTaskSummaryStatusEnum.failed: 'failed',
  DeviceTaskSummaryStatusEnum.cancelled: 'cancelled',
};
