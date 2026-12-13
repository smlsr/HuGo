// GENERATED CODE - DO NOT MODIFY BY HAND

part of 'routine_run_output.dart';

// **************************************************************************
// CopyWithGenerator
// **************************************************************************

abstract class _$RoutineRunOutputCWProxy {
  RoutineRunOutput routineId(String routineId);

  RoutineRunOutput fireId(String fireId);

  RoutineRunOutput runId(String? runId);

  RoutineRunOutput sentinel(ReplySentinel sentinel);

  RoutineRunOutput summary(String? summary);

  RoutineRunOutput outputMessageId(String? outputMessageId);

  RoutineRunOutput deliveredTo(List<DeliveryTarget>? deliveredTo);

  RoutineRunOutput attachments(List<Attachment>? attachments);

  RoutineRunOutput completedAt(DateTime? completedAt);

  /// This function **does support** nullification of nullable fields. All `null` values passed to `non-nullable` fields will be ignored. You can also use `RoutineRunOutput(...).copyWith.fieldName(...)` to override fields one at a time with nullification support.
  ///
  /// Usage
  /// ```dart
  /// RoutineRunOutput(...).copyWith(id: 12, name: "My name")
  /// ````
  RoutineRunOutput call({
    String routineId,
    String fireId,
    String? runId,
    ReplySentinel sentinel,
    String? summary,
    String? outputMessageId,
    List<DeliveryTarget>? deliveredTo,
    List<Attachment>? attachments,
    DateTime? completedAt,
  });
}

/// Proxy class for `copyWith` functionality. This is a callable class and can be used as follows: `instanceOfRoutineRunOutput.copyWith(...)`. Additionally contains functions for specific fields e.g. `instanceOfRoutineRunOutput.copyWith.fieldName(...)`
class _$RoutineRunOutputCWProxyImpl implements _$RoutineRunOutputCWProxy {
  const _$RoutineRunOutputCWProxyImpl(this._value);

  final RoutineRunOutput _value;

  @override
  RoutineRunOutput routineId(String routineId) => this(routineId: routineId);

  @override
  RoutineRunOutput fireId(String fireId) => this(fireId: fireId);

  @override
  RoutineRunOutput runId(String? runId) => this(runId: runId);

  @override
  RoutineRunOutput sentinel(ReplySentinel sentinel) => this(sentinel: sentinel);

  @override
  RoutineRunOutput summary(String? summary) => this(summary: summary);

  @override
  RoutineRunOutput outputMessageId(String? outputMessageId) =>
      this(outputMessageId: outputMessageId);

  @override
  RoutineRunOutput deliveredTo(List<DeliveryTarget>? deliveredTo) =>
      this(deliveredTo: deliveredTo);

  @override
  RoutineRunOutput attachments(List<Attachment>? attachments) =>
      this(attachments: attachments);

  @override
  RoutineRunOutput completedAt(DateTime? completedAt) =>
      this(completedAt: completedAt);

  @override
  /// This function **does support** nullification of nullable fields. All `null` values passed to `non-nullable` fields will be ignored. You can also use `RoutineRunOutput(...).copyWith.fieldName(...)` to override fields one at a time with nullification support.
  ///
  /// Usage
  /// ```dart
  /// RoutineRunOutput(...).copyWith(id: 12, name: "My name")
  /// ````
  RoutineRunOutput call({
    Object? routineId = const $CopyWithPlaceholder(),
    Object? fireId = const $CopyWithPlaceholder(),
    Object? runId = const $CopyWithPlaceholder(),
    Object? sentinel = const $CopyWithPlaceholder(),
    Object? summary = const $CopyWithPlaceholder(),
    Object? outputMessageId = const $CopyWithPlaceholder(),
    Object? deliveredTo = const $CopyWithPlaceholder(),
    Object? attachments = const $CopyWithPlaceholder(),
    Object? completedAt = const $CopyWithPlaceholder(),
  }) {
    return RoutineRunOutput(
      routineId: routineId == const $CopyWithPlaceholder()
          ? _value.routineId
          // ignore: cast_nullable_to_non_nullable
          : routineId as String,
      fireId: fireId == const $CopyWithPlaceholder()
          ? _value.fireId
          // ignore: cast_nullable_to_non_nullable
          : fireId as String,
      runId: runId == const $CopyWithPlaceholder()
          ? _value.runId
          // ignore: cast_nullable_to_non_nullable
          : runId as String?,
      sentinel: sentinel == const $CopyWithPlaceholder()
          ? _value.sentinel
          // ignore: cast_nullable_to_non_nullable
          : sentinel as ReplySentinel,
      summary: summary == const $CopyWithPlaceholder()
          ? _value.summary
          // ignore: cast_nullable_to_non_nullable
          : summary as String?,
      outputMessageId: outputMessageId == const $CopyWithPlaceholder()
          ? _value.outputMessageId
          // ignore: cast_nullable_to_non_nullable
          : outputMessageId as String?,
      deliveredTo: deliveredTo == const $CopyWithPlaceholder()
          ? _value.deliveredTo
          // ignore: cast_nullable_to_non_nullable
          : deliveredTo as List<DeliveryTarget>?,
      attachments: attachments == const $CopyWithPlaceholder()
          ? _value.attachments
          // ignore: cast_nullable_to_non_nullable
          : attachments as List<Attachment>?,
      completedAt: completedAt == const $CopyWithPlaceholder()
          ? _value.completedAt
          // ignore: cast_nullable_to_non_nullable
          : completedAt as DateTime?,
    );
  }
}

extension $RoutineRunOutputCopyWith on RoutineRunOutput {
  /// Returns a callable class that can be used as follows: `instanceOfRoutineRunOutput.copyWith(...)` or like so:`instanceOfRoutineRunOutput.copyWith.fieldName(...)`.
  // ignore: library_private_types_in_public_api
  _$RoutineRunOutputCWProxy get copyWith => _$RoutineRunOutputCWProxyImpl(this);
}

// **************************************************************************
// JsonSerializableGenerator
// **************************************************************************

RoutineRunOutput _$RoutineRunOutputFromJson(Map<String, dynamic> json) =>
    $checkedCreate(
      'RoutineRunOutput',
      json,
      ($checkedConvert) {
        $checkKeys(
          json,
          requiredKeys: const ['routine_id', 'fire_id', 'sentinel'],
        );
        final val = RoutineRunOutput(
          routineId: $checkedConvert('routine_id', (v) => v as String),
          fireId: $checkedConvert('fire_id', (v) => v as String),
          runId: $checkedConvert('run_id', (v) => v as String?),
          sentinel: $checkedConvert(
            'sentinel',
            (v) => $enumDecode(_$ReplySentinelEnumMap, v),
          ),
          summary: $checkedConvert('summary', (v) => v as String?),
          outputMessageId: $checkedConvert(
            'output_message_id',
            (v) => v as String?,
          ),
          deliveredTo: $checkedConvert(
            'delivered_to',
            (v) => (v as List<dynamic>?)
                ?.map((e) => DeliveryTarget.fromJson(e as Map<String, dynamic>))
                .toList(),
          ),
          attachments: $checkedConvert(
            'attachments',
            (v) => (v as List<dynamic>?)
                ?.map((e) => Attachment.fromJson(e as Map<String, dynamic>))
                .toList(),
          ),
          completedAt: $checkedConvert(
            'completed_at',
            (v) => v == null ? null : DateTime.parse(v as String),
          ),
        );
        return val;
      },
      fieldKeyMap: const {
        'routineId': 'routine_id',
        'fireId': 'fire_id',
        'runId': 'run_id',
        'outputMessageId': 'output_message_id',
        'deliveredTo': 'delivered_to',
        'completedAt': 'completed_at',
      },
    );

Map<String, dynamic> _$RoutineRunOutputToJson(RoutineRunOutput instance) =>
    <String, dynamic>{
      'routine_id': instance.routineId,
      'fire_id': instance.fireId,
      'run_id': ?instance.runId,
      'sentinel': _$ReplySentinelEnumMap[instance.sentinel]!,
      'summary': ?instance.summary,
      'output_message_id': ?instance.outputMessageId,
      'delivered_to': ?instance.deliveredTo?.map((e) => e.toJson()).toList(),
      'attachments': ?instance.attachments?.map((e) => e.toJson()).toList(),
      'completed_at': ?instance.completedAt?.toIso8601String(),
    };

const _$ReplySentinelEnumMap = {
  ReplySentinel.none: 'none',
  ReplySentinel.silent: 'silent',
  ReplySentinel.needsInput: 'needs_input',
  ReplySentinel.failure: 'failure',
};
