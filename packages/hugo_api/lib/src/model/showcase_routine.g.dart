// GENERATED CODE - DO NOT MODIFY BY HAND

part of 'showcase_routine.dart';

// **************************************************************************
// CopyWithGenerator
// **************************************************************************

abstract class _$ShowcaseRoutineCWProxy {
  ShowcaseRoutine key(String key);

  ShowcaseRoutine bot(String bot);

  ShowcaseRoutine name(String name);

  ShowcaseRoutine instruction(String instruction);

  ShowcaseRoutine model(Map<String, Object?>? model);

  ShowcaseRoutine enabled(bool enabled);

  ShowcaseRoutine rememberItems(bool rememberItems);

  ShowcaseRoutine retry(String retry);

  ShowcaseRoutine workflowMode(String workflowMode);

  ShowcaseRoutine briefingTemplate(String? briefingTemplate);

  ShowcaseRoutine triggers(List<ShowcaseTrigger> triggers);

  ShowcaseRoutine steps(List<ShowcaseStep>? steps);

  /// This function **does support** nullification of nullable fields. All `null` values passed to `non-nullable` fields will be ignored. You can also use `ShowcaseRoutine(...).copyWith.fieldName(...)` to override fields one at a time with nullification support.
  ///
  /// Usage
  /// ```dart
  /// ShowcaseRoutine(...).copyWith(id: 12, name: "My name")
  /// ````
  ShowcaseRoutine call({
    String key,
    String bot,
    String name,
    String instruction,
    Map<String, Object?>? model,
    bool enabled,
    bool rememberItems,
    String retry,
    String workflowMode,
    String? briefingTemplate,
    List<ShowcaseTrigger> triggers,
    List<ShowcaseStep>? steps,
  });
}

/// Proxy class for `copyWith` functionality. This is a callable class and can be used as follows: `instanceOfShowcaseRoutine.copyWith(...)`. Additionally contains functions for specific fields e.g. `instanceOfShowcaseRoutine.copyWith.fieldName(...)`
class _$ShowcaseRoutineCWProxyImpl implements _$ShowcaseRoutineCWProxy {
  const _$ShowcaseRoutineCWProxyImpl(this._value);

  final ShowcaseRoutine _value;

  @override
  ShowcaseRoutine key(String key) => this(key: key);

  @override
  ShowcaseRoutine bot(String bot) => this(bot: bot);

  @override
  ShowcaseRoutine name(String name) => this(name: name);

  @override
  ShowcaseRoutine instruction(String instruction) =>
      this(instruction: instruction);

  @override
  ShowcaseRoutine model(Map<String, Object?>? model) => this(model: model);

  @override
  ShowcaseRoutine enabled(bool enabled) => this(enabled: enabled);

  @override
  ShowcaseRoutine rememberItems(bool rememberItems) =>
      this(rememberItems: rememberItems);

  @override
  ShowcaseRoutine retry(String retry) => this(retry: retry);

  @override
  ShowcaseRoutine workflowMode(String workflowMode) =>
      this(workflowMode: workflowMode);

  @override
  ShowcaseRoutine briefingTemplate(String? briefingTemplate) =>
      this(briefingTemplate: briefingTemplate);

  @override
  ShowcaseRoutine triggers(List<ShowcaseTrigger> triggers) =>
      this(triggers: triggers);

  @override
  ShowcaseRoutine steps(List<ShowcaseStep>? steps) => this(steps: steps);

  @override
  /// This function **does support** nullification of nullable fields. All `null` values passed to `non-nullable` fields will be ignored. You can also use `ShowcaseRoutine(...).copyWith.fieldName(...)` to override fields one at a time with nullification support.
  ///
  /// Usage
  /// ```dart
  /// ShowcaseRoutine(...).copyWith(id: 12, name: "My name")
  /// ````
  ShowcaseRoutine call({
    Object? key = const $CopyWithPlaceholder(),
    Object? bot = const $CopyWithPlaceholder(),
    Object? name = const $CopyWithPlaceholder(),
    Object? instruction = const $CopyWithPlaceholder(),
    Object? model = const $CopyWithPlaceholder(),
    Object? enabled = const $CopyWithPlaceholder(),
    Object? rememberItems = const $CopyWithPlaceholder(),
    Object? retry = const $CopyWithPlaceholder(),
    Object? workflowMode = const $CopyWithPlaceholder(),
    Object? briefingTemplate = const $CopyWithPlaceholder(),
    Object? triggers = const $CopyWithPlaceholder(),
    Object? steps = const $CopyWithPlaceholder(),
  }) {
    return ShowcaseRoutine(
      key: key == const $CopyWithPlaceholder()
          ? _value.key
          // ignore: cast_nullable_to_non_nullable
          : key as String,
      bot: bot == const $CopyWithPlaceholder()
          ? _value.bot
          // ignore: cast_nullable_to_non_nullable
          : bot as String,
      name: name == const $CopyWithPlaceholder()
          ? _value.name
          // ignore: cast_nullable_to_non_nullable
          : name as String,
      instruction: instruction == const $CopyWithPlaceholder()
          ? _value.instruction
          // ignore: cast_nullable_to_non_nullable
          : instruction as String,
      model: model == const $CopyWithPlaceholder()
          ? _value.model
          // ignore: cast_nullable_to_non_nullable
          : model as Map<String, Object?>?,
      enabled: enabled == const $CopyWithPlaceholder()
          ? _value.enabled
          // ignore: cast_nullable_to_non_nullable
          : enabled as bool,
      rememberItems: rememberItems == const $CopyWithPlaceholder()
          ? _value.rememberItems
          // ignore: cast_nullable_to_non_nullable
          : rememberItems as bool,
      retry: retry == const $CopyWithPlaceholder()
          ? _value.retry
          // ignore: cast_nullable_to_non_nullable
          : retry as String,
      workflowMode: workflowMode == const $CopyWithPlaceholder()
          ? _value.workflowMode
          // ignore: cast_nullable_to_non_nullable
          : workflowMode as String,
      briefingTemplate: briefingTemplate == const $CopyWithPlaceholder()
          ? _value.briefingTemplate
          // ignore: cast_nullable_to_non_nullable
          : briefingTemplate as String?,
      triggers: triggers == const $CopyWithPlaceholder()
          ? _value.triggers
          // ignore: cast_nullable_to_non_nullable
          : triggers as List<ShowcaseTrigger>,
      steps: steps == const $CopyWithPlaceholder()
          ? _value.steps
          // ignore: cast_nullable_to_non_nullable
          : steps as List<ShowcaseStep>?,
    );
  }
}

extension $ShowcaseRoutineCopyWith on ShowcaseRoutine {
  /// Returns a callable class that can be used as follows: `instanceOfShowcaseRoutine.copyWith(...)` or like so:`instanceOfShowcaseRoutine.copyWith.fieldName(...)`.
  // ignore: library_private_types_in_public_api
  _$ShowcaseRoutineCWProxy get copyWith => _$ShowcaseRoutineCWProxyImpl(this);
}

// **************************************************************************
// JsonSerializableGenerator
// **************************************************************************

ShowcaseRoutine _$ShowcaseRoutineFromJson(Map<String, dynamic> json) =>
    $checkedCreate(
      'ShowcaseRoutine',
      json,
      ($checkedConvert) {
        $checkKeys(
          json,
          requiredKeys: const [
            'key',
            'bot',
            'name',
            'instruction',
            'enabled',
            'remember_items',
            'retry',
            'workflow_mode',
            'triggers',
          ],
        );
        final val = ShowcaseRoutine(
          key: $checkedConvert('key', (v) => v as String),
          bot: $checkedConvert('bot', (v) => v as String),
          name: $checkedConvert('name', (v) => v as String),
          instruction: $checkedConvert('instruction', (v) => v as String),
          model: $checkedConvert('model', (v) => v as Map<String, dynamic>?),
          enabled: $checkedConvert('enabled', (v) => v as bool),
          rememberItems: $checkedConvert('remember_items', (v) => v as bool),
          retry: $checkedConvert('retry', (v) => v as String),
          workflowMode: $checkedConvert('workflow_mode', (v) => v as String),
          briefingTemplate: $checkedConvert(
            'briefing_template',
            (v) => v as String?,
          ),
          triggers: $checkedConvert(
            'triggers',
            (v) => (v as List<dynamic>)
                .map((e) => ShowcaseTrigger.fromJson(e as Map<String, dynamic>))
                .toList(),
          ),
          steps: $checkedConvert(
            'steps',
            (v) => (v as List<dynamic>?)
                ?.map((e) => ShowcaseStep.fromJson(e as Map<String, dynamic>))
                .toList(),
          ),
        );
        return val;
      },
      fieldKeyMap: const {
        'rememberItems': 'remember_items',
        'workflowMode': 'workflow_mode',
        'briefingTemplate': 'briefing_template',
      },
    );

Map<String, dynamic> _$ShowcaseRoutineToJson(ShowcaseRoutine instance) =>
    <String, dynamic>{
      'key': instance.key,
      'bot': instance.bot,
      'name': instance.name,
      'instruction': instance.instruction,
      'model': ?instance.model,
      'enabled': instance.enabled,
      'remember_items': instance.rememberItems,
      'retry': instance.retry,
      'workflow_mode': instance.workflowMode,
      'briefing_template': ?instance.briefingTemplate,
      'triggers': instance.triggers.map((e) => e.toJson()).toList(),
      'steps': ?instance.steps?.map((e) => e.toJson()).toList(),
    };
