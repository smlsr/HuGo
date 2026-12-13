// GENERATED CODE - DO NOT MODIFY BY HAND

part of 'routine_step.dart';

// **************************************************************************
// CopyWithGenerator
// **************************************************************************

abstract class _$RoutineStepCWProxy {
  RoutineStep id(String? id);

  RoutineStep routineId(String? routineId);

  RoutineStep stepKey(String? stepKey);

  RoutineStep title(String? title);

  RoutineStep stepOrder(int? stepOrder);

  RoutineStep dependsOn(List<String>? dependsOn);

  RoutineStep conditionCel(String? conditionCel);

  RoutineStep toolOrPrompt(Map<String, Object?>? toolOrPrompt);

  RoutineStep timeoutSec(int? timeoutSec);

  RoutineStep retryPolicy(Map<String, Object?>? retryPolicy);

  RoutineStep onFailure(RoutineStepOnFailureEnum? onFailure);

  RoutineStep createdAt(DateTime? createdAt);

  /// This function **does support** nullification of nullable fields. All `null` values passed to `non-nullable` fields will be ignored. You can also use `RoutineStep(...).copyWith.fieldName(...)` to override fields one at a time with nullification support.
  ///
  /// Usage
  /// ```dart
  /// RoutineStep(...).copyWith(id: 12, name: "My name")
  /// ````
  RoutineStep call({
    String? id,
    String? routineId,
    String? stepKey,
    String? title,
    int? stepOrder,
    List<String>? dependsOn,
    String? conditionCel,
    Map<String, Object?>? toolOrPrompt,
    int? timeoutSec,
    Map<String, Object?>? retryPolicy,
    RoutineStepOnFailureEnum? onFailure,
    DateTime? createdAt,
  });
}

/// Proxy class for `copyWith` functionality. This is a callable class and can be used as follows: `instanceOfRoutineStep.copyWith(...)`. Additionally contains functions for specific fields e.g. `instanceOfRoutineStep.copyWith.fieldName(...)`
class _$RoutineStepCWProxyImpl implements _$RoutineStepCWProxy {
  const _$RoutineStepCWProxyImpl(this._value);

  final RoutineStep _value;

  @override
  RoutineStep id(String? id) => this(id: id);

  @override
  RoutineStep routineId(String? routineId) => this(routineId: routineId);

  @override
  RoutineStep stepKey(String? stepKey) => this(stepKey: stepKey);

  @override
  RoutineStep title(String? title) => this(title: title);

  @override
  RoutineStep stepOrder(int? stepOrder) => this(stepOrder: stepOrder);

  @override
  RoutineStep dependsOn(List<String>? dependsOn) => this(dependsOn: dependsOn);

  @override
  RoutineStep conditionCel(String? conditionCel) =>
      this(conditionCel: conditionCel);

  @override
  RoutineStep toolOrPrompt(Map<String, Object?>? toolOrPrompt) =>
      this(toolOrPrompt: toolOrPrompt);

  @override
  RoutineStep timeoutSec(int? timeoutSec) => this(timeoutSec: timeoutSec);

  @override
  RoutineStep retryPolicy(Map<String, Object?>? retryPolicy) =>
      this(retryPolicy: retryPolicy);

  @override
  RoutineStep onFailure(RoutineStepOnFailureEnum? onFailure) =>
      this(onFailure: onFailure);

  @override
  RoutineStep createdAt(DateTime? createdAt) => this(createdAt: createdAt);

  @override
  /// This function **does support** nullification of nullable fields. All `null` values passed to `non-nullable` fields will be ignored. You can also use `RoutineStep(...).copyWith.fieldName(...)` to override fields one at a time with nullification support.
  ///
  /// Usage
  /// ```dart
  /// RoutineStep(...).copyWith(id: 12, name: "My name")
  /// ````
  RoutineStep call({
    Object? id = const $CopyWithPlaceholder(),
    Object? routineId = const $CopyWithPlaceholder(),
    Object? stepKey = const $CopyWithPlaceholder(),
    Object? title = const $CopyWithPlaceholder(),
    Object? stepOrder = const $CopyWithPlaceholder(),
    Object? dependsOn = const $CopyWithPlaceholder(),
    Object? conditionCel = const $CopyWithPlaceholder(),
    Object? toolOrPrompt = const $CopyWithPlaceholder(),
    Object? timeoutSec = const $CopyWithPlaceholder(),
    Object? retryPolicy = const $CopyWithPlaceholder(),
    Object? onFailure = const $CopyWithPlaceholder(),
    Object? createdAt = const $CopyWithPlaceholder(),
  }) {
    return RoutineStep(
      id: id == const $CopyWithPlaceholder()
          ? _value.id
          // ignore: cast_nullable_to_non_nullable
          : id as String?,
      routineId: routineId == const $CopyWithPlaceholder()
          ? _value.routineId
          // ignore: cast_nullable_to_non_nullable
          : routineId as String?,
      stepKey: stepKey == const $CopyWithPlaceholder()
          ? _value.stepKey
          // ignore: cast_nullable_to_non_nullable
          : stepKey as String?,
      title: title == const $CopyWithPlaceholder()
          ? _value.title
          // ignore: cast_nullable_to_non_nullable
          : title as String?,
      stepOrder: stepOrder == const $CopyWithPlaceholder()
          ? _value.stepOrder
          // ignore: cast_nullable_to_non_nullable
          : stepOrder as int?,
      dependsOn: dependsOn == const $CopyWithPlaceholder()
          ? _value.dependsOn
          // ignore: cast_nullable_to_non_nullable
          : dependsOn as List<String>?,
      conditionCel: conditionCel == const $CopyWithPlaceholder()
          ? _value.conditionCel
          // ignore: cast_nullable_to_non_nullable
          : conditionCel as String?,
      toolOrPrompt: toolOrPrompt == const $CopyWithPlaceholder()
          ? _value.toolOrPrompt
          // ignore: cast_nullable_to_non_nullable
          : toolOrPrompt as Map<String, Object?>?,
      timeoutSec: timeoutSec == const $CopyWithPlaceholder()
          ? _value.timeoutSec
          // ignore: cast_nullable_to_non_nullable
          : timeoutSec as int?,
      retryPolicy: retryPolicy == const $CopyWithPlaceholder()
          ? _value.retryPolicy
          // ignore: cast_nullable_to_non_nullable
          : retryPolicy as Map<String, Object?>?,
      onFailure: onFailure == const $CopyWithPlaceholder()
          ? _value.onFailure
          // ignore: cast_nullable_to_non_nullable
          : onFailure as RoutineStepOnFailureEnum?,
      createdAt: createdAt == const $CopyWithPlaceholder()
          ? _value.createdAt
          // ignore: cast_nullable_to_non_nullable
          : createdAt as DateTime?,
    );
  }
}

extension $RoutineStepCopyWith on RoutineStep {
  /// Returns a callable class that can be used as follows: `instanceOfRoutineStep.copyWith(...)` or like so:`instanceOfRoutineStep.copyWith.fieldName(...)`.
  // ignore: library_private_types_in_public_api
  _$RoutineStepCWProxy get copyWith => _$RoutineStepCWProxyImpl(this);
}

// **************************************************************************
// JsonSerializableGenerator
// **************************************************************************

RoutineStep _$RoutineStepFromJson(Map<String, dynamic> json) => $checkedCreate(
  'RoutineStep',
  json,
  ($checkedConvert) {
    final val = RoutineStep(
      id: $checkedConvert('id', (v) => v as String?),
      routineId: $checkedConvert('routine_id', (v) => v as String?),
      stepKey: $checkedConvert('step_key', (v) => v as String?),
      title: $checkedConvert('title', (v) => v as String?),
      stepOrder: $checkedConvert('step_order', (v) => (v as num?)?.toInt()),
      dependsOn: $checkedConvert(
        'depends_on',
        (v) => (v as List<dynamic>?)?.map((e) => e as String).toList(),
      ),
      conditionCel: $checkedConvert('condition_cel', (v) => v as String?),
      toolOrPrompt: $checkedConvert(
        'tool_or_prompt',
        (v) => v as Map<String, dynamic>?,
      ),
      timeoutSec: $checkedConvert('timeout_sec', (v) => (v as num?)?.toInt()),
      retryPolicy: $checkedConvert(
        'retry_policy',
        (v) => v as Map<String, dynamic>?,
      ),
      onFailure: $checkedConvert(
        'on_failure',
        (v) => $enumDecodeNullable(_$RoutineStepOnFailureEnumEnumMap, v),
      ),
      createdAt: $checkedConvert(
        'created_at',
        (v) => v == null ? null : DateTime.parse(v as String),
      ),
    );
    return val;
  },
  fieldKeyMap: const {
    'routineId': 'routine_id',
    'stepKey': 'step_key',
    'stepOrder': 'step_order',
    'dependsOn': 'depends_on',
    'conditionCel': 'condition_cel',
    'toolOrPrompt': 'tool_or_prompt',
    'timeoutSec': 'timeout_sec',
    'retryPolicy': 'retry_policy',
    'onFailure': 'on_failure',
    'createdAt': 'created_at',
  },
);

Map<String, dynamic> _$RoutineStepToJson(RoutineStep instance) =>
    <String, dynamic>{
      'id': ?instance.id,
      'routine_id': ?instance.routineId,
      'step_key': ?instance.stepKey,
      'title': ?instance.title,
      'step_order': ?instance.stepOrder,
      'depends_on': ?instance.dependsOn,
      'condition_cel': ?instance.conditionCel,
      'tool_or_prompt': ?instance.toolOrPrompt,
      'timeout_sec': ?instance.timeoutSec,
      'retry_policy': ?instance.retryPolicy,
      'on_failure': ?_$RoutineStepOnFailureEnumEnumMap[instance.onFailure],
      'created_at': ?instance.createdAt?.toIso8601String(),
    };

const _$RoutineStepOnFailureEnumEnumMap = {
  RoutineStepOnFailureEnum.continue_: 'continue',
  RoutineStepOnFailureEnum.abort: 'abort',
  RoutineStepOnFailureEnum.fallback: 'fallback',
};
