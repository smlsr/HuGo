// GENERATED CODE - DO NOT MODIFY BY HAND

part of 'showcase_step.dart';

// **************************************************************************
// CopyWithGenerator
// **************************************************************************

abstract class _$ShowcaseStepCWProxy {
  ShowcaseStep stepKey(String stepKey);

  ShowcaseStep title(String title);

  ShowcaseStep dependsOn(List<String> dependsOn);

  ShowcaseStep conditionCel(String? conditionCel);

  ShowcaseStep toolOrPrompt(Map<String, Object?> toolOrPrompt);

  ShowcaseStep timeoutSec(int timeoutSec);

  ShowcaseStep retryPolicy(Map<String, Object?>? retryPolicy);

  ShowcaseStep onFailure(String onFailure);

  /// This function **does support** nullification of nullable fields. All `null` values passed to `non-nullable` fields will be ignored. You can also use `ShowcaseStep(...).copyWith.fieldName(...)` to override fields one at a time with nullification support.
  ///
  /// Usage
  /// ```dart
  /// ShowcaseStep(...).copyWith(id: 12, name: "My name")
  /// ````
  ShowcaseStep call({
    String stepKey,
    String title,
    List<String> dependsOn,
    String? conditionCel,
    Map<String, Object?> toolOrPrompt,
    int timeoutSec,
    Map<String, Object?>? retryPolicy,
    String onFailure,
  });
}

/// Proxy class for `copyWith` functionality. This is a callable class and can be used as follows: `instanceOfShowcaseStep.copyWith(...)`. Additionally contains functions for specific fields e.g. `instanceOfShowcaseStep.copyWith.fieldName(...)`
class _$ShowcaseStepCWProxyImpl implements _$ShowcaseStepCWProxy {
  const _$ShowcaseStepCWProxyImpl(this._value);

  final ShowcaseStep _value;

  @override
  ShowcaseStep stepKey(String stepKey) => this(stepKey: stepKey);

  @override
  ShowcaseStep title(String title) => this(title: title);

  @override
  ShowcaseStep dependsOn(List<String> dependsOn) => this(dependsOn: dependsOn);

  @override
  ShowcaseStep conditionCel(String? conditionCel) =>
      this(conditionCel: conditionCel);

  @override
  ShowcaseStep toolOrPrompt(Map<String, Object?> toolOrPrompt) =>
      this(toolOrPrompt: toolOrPrompt);

  @override
  ShowcaseStep timeoutSec(int timeoutSec) => this(timeoutSec: timeoutSec);

  @override
  ShowcaseStep retryPolicy(Map<String, Object?>? retryPolicy) =>
      this(retryPolicy: retryPolicy);

  @override
  ShowcaseStep onFailure(String onFailure) => this(onFailure: onFailure);

  @override
  /// This function **does support** nullification of nullable fields. All `null` values passed to `non-nullable` fields will be ignored. You can also use `ShowcaseStep(...).copyWith.fieldName(...)` to override fields one at a time with nullification support.
  ///
  /// Usage
  /// ```dart
  /// ShowcaseStep(...).copyWith(id: 12, name: "My name")
  /// ````
  ShowcaseStep call({
    Object? stepKey = const $CopyWithPlaceholder(),
    Object? title = const $CopyWithPlaceholder(),
    Object? dependsOn = const $CopyWithPlaceholder(),
    Object? conditionCel = const $CopyWithPlaceholder(),
    Object? toolOrPrompt = const $CopyWithPlaceholder(),
    Object? timeoutSec = const $CopyWithPlaceholder(),
    Object? retryPolicy = const $CopyWithPlaceholder(),
    Object? onFailure = const $CopyWithPlaceholder(),
  }) {
    return ShowcaseStep(
      stepKey: stepKey == const $CopyWithPlaceholder()
          ? _value.stepKey
          // ignore: cast_nullable_to_non_nullable
          : stepKey as String,
      title: title == const $CopyWithPlaceholder()
          ? _value.title
          // ignore: cast_nullable_to_non_nullable
          : title as String,
      dependsOn: dependsOn == const $CopyWithPlaceholder()
          ? _value.dependsOn
          // ignore: cast_nullable_to_non_nullable
          : dependsOn as List<String>,
      conditionCel: conditionCel == const $CopyWithPlaceholder()
          ? _value.conditionCel
          // ignore: cast_nullable_to_non_nullable
          : conditionCel as String?,
      toolOrPrompt: toolOrPrompt == const $CopyWithPlaceholder()
          ? _value.toolOrPrompt
          // ignore: cast_nullable_to_non_nullable
          : toolOrPrompt as Map<String, Object?>,
      timeoutSec: timeoutSec == const $CopyWithPlaceholder()
          ? _value.timeoutSec
          // ignore: cast_nullable_to_non_nullable
          : timeoutSec as int,
      retryPolicy: retryPolicy == const $CopyWithPlaceholder()
          ? _value.retryPolicy
          // ignore: cast_nullable_to_non_nullable
          : retryPolicy as Map<String, Object?>?,
      onFailure: onFailure == const $CopyWithPlaceholder()
          ? _value.onFailure
          // ignore: cast_nullable_to_non_nullable
          : onFailure as String,
    );
  }
}

extension $ShowcaseStepCopyWith on ShowcaseStep {
  /// Returns a callable class that can be used as follows: `instanceOfShowcaseStep.copyWith(...)` or like so:`instanceOfShowcaseStep.copyWith.fieldName(...)`.
  // ignore: library_private_types_in_public_api
  _$ShowcaseStepCWProxy get copyWith => _$ShowcaseStepCWProxyImpl(this);
}

// **************************************************************************
// JsonSerializableGenerator
// **************************************************************************

ShowcaseStep _$ShowcaseStepFromJson(Map<String, dynamic> json) =>
    $checkedCreate(
      'ShowcaseStep',
      json,
      ($checkedConvert) {
        $checkKeys(
          json,
          requiredKeys: const [
            'step_key',
            'title',
            'depends_on',
            'tool_or_prompt',
            'timeout_sec',
            'on_failure',
          ],
        );
        final val = ShowcaseStep(
          stepKey: $checkedConvert('step_key', (v) => v as String),
          title: $checkedConvert('title', (v) => v as String),
          dependsOn: $checkedConvert(
            'depends_on',
            (v) => (v as List<dynamic>).map((e) => e as String).toList(),
          ),
          conditionCel: $checkedConvert('condition_cel', (v) => v as String?),
          toolOrPrompt: $checkedConvert(
            'tool_or_prompt',
            (v) => v as Map<String, dynamic>,
          ),
          timeoutSec: $checkedConvert('timeout_sec', (v) => (v as num).toInt()),
          retryPolicy: $checkedConvert(
            'retry_policy',
            (v) => v as Map<String, dynamic>?,
          ),
          onFailure: $checkedConvert('on_failure', (v) => v as String),
        );
        return val;
      },
      fieldKeyMap: const {
        'stepKey': 'step_key',
        'dependsOn': 'depends_on',
        'conditionCel': 'condition_cel',
        'toolOrPrompt': 'tool_or_prompt',
        'timeoutSec': 'timeout_sec',
        'retryPolicy': 'retry_policy',
        'onFailure': 'on_failure',
      },
    );

Map<String, dynamic> _$ShowcaseStepToJson(ShowcaseStep instance) =>
    <String, dynamic>{
      'step_key': instance.stepKey,
      'title': instance.title,
      'depends_on': instance.dependsOn,
      'condition_cel': ?instance.conditionCel,
      'tool_or_prompt': instance.toolOrPrompt,
      'timeout_sec': instance.timeoutSec,
      'retry_policy': ?instance.retryPolicy,
      'on_failure': instance.onFailure,
    };
