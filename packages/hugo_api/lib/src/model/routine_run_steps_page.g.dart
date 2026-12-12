// GENERATED CODE - DO NOT MODIFY BY HAND

part of 'routine_run_steps_page.dart';

// **************************************************************************
// CopyWithGenerator
// **************************************************************************

abstract class _$RoutineRunStepsPageCWProxy {
  RoutineRunStepsPage fireId(String fireId);

  RoutineRunStepsPage routineId(String routineId);

  RoutineRunStepsPage workflowMode(
    RoutineRunStepsPageWorkflowModeEnum workflowMode,
  );

  RoutineRunStepsPage status(String? status);

  RoutineRunStepsPage briefingUrl(String? briefingUrl);

  RoutineRunStepsPage briefingTemplate(String? briefingTemplate);

  RoutineRunStepsPage items(List<RoutineStepRun> items);

  RoutineRunStepsPage nextCursor(String? nextCursor);

  /// This function **does support** nullification of nullable fields. All `null` values passed to `non-nullable` fields will be ignored. You can also use `RoutineRunStepsPage(...).copyWith.fieldName(...)` to override fields one at a time with nullification support.
  ///
  /// Usage
  /// ```dart
  /// RoutineRunStepsPage(...).copyWith(id: 12, name: "My name")
  /// ````
  RoutineRunStepsPage call({
    String fireId,
    String routineId,
    RoutineRunStepsPageWorkflowModeEnum workflowMode,
    String? status,
    String? briefingUrl,
    String? briefingTemplate,
    List<RoutineStepRun> items,
    String? nextCursor,
  });
}

/// Proxy class for `copyWith` functionality. This is a callable class and can be used as follows: `instanceOfRoutineRunStepsPage.copyWith(...)`. Additionally contains functions for specific fields e.g. `instanceOfRoutineRunStepsPage.copyWith.fieldName(...)`
class _$RoutineRunStepsPageCWProxyImpl implements _$RoutineRunStepsPageCWProxy {
  const _$RoutineRunStepsPageCWProxyImpl(this._value);

  final RoutineRunStepsPage _value;

  @override
  RoutineRunStepsPage fireId(String fireId) => this(fireId: fireId);

  @override
  RoutineRunStepsPage routineId(String routineId) => this(routineId: routineId);

  @override
  RoutineRunStepsPage workflowMode(
    RoutineRunStepsPageWorkflowModeEnum workflowMode,
  ) => this(workflowMode: workflowMode);

  @override
  RoutineRunStepsPage status(String? status) => this(status: status);

  @override
  RoutineRunStepsPage briefingUrl(String? briefingUrl) =>
      this(briefingUrl: briefingUrl);

  @override
  RoutineRunStepsPage briefingTemplate(String? briefingTemplate) =>
      this(briefingTemplate: briefingTemplate);

  @override
  RoutineRunStepsPage items(List<RoutineStepRun> items) => this(items: items);

  @override
  RoutineRunStepsPage nextCursor(String? nextCursor) =>
      this(nextCursor: nextCursor);

  @override
  /// This function **does support** nullification of nullable fields. All `null` values passed to `non-nullable` fields will be ignored. You can also use `RoutineRunStepsPage(...).copyWith.fieldName(...)` to override fields one at a time with nullification support.
  ///
  /// Usage
  /// ```dart
  /// RoutineRunStepsPage(...).copyWith(id: 12, name: "My name")
  /// ````
  RoutineRunStepsPage call({
    Object? fireId = const $CopyWithPlaceholder(),
    Object? routineId = const $CopyWithPlaceholder(),
    Object? workflowMode = const $CopyWithPlaceholder(),
    Object? status = const $CopyWithPlaceholder(),
    Object? briefingUrl = const $CopyWithPlaceholder(),
    Object? briefingTemplate = const $CopyWithPlaceholder(),
    Object? items = const $CopyWithPlaceholder(),
    Object? nextCursor = const $CopyWithPlaceholder(),
  }) {
    return RoutineRunStepsPage(
      fireId: fireId == const $CopyWithPlaceholder()
          ? _value.fireId
          // ignore: cast_nullable_to_non_nullable
          : fireId as String,
      routineId: routineId == const $CopyWithPlaceholder()
          ? _value.routineId
          // ignore: cast_nullable_to_non_nullable
          : routineId as String,
      workflowMode: workflowMode == const $CopyWithPlaceholder()
          ? _value.workflowMode
          // ignore: cast_nullable_to_non_nullable
          : workflowMode as RoutineRunStepsPageWorkflowModeEnum,
      status: status == const $CopyWithPlaceholder()
          ? _value.status
          // ignore: cast_nullable_to_non_nullable
          : status as String?,
      briefingUrl: briefingUrl == const $CopyWithPlaceholder()
          ? _value.briefingUrl
          // ignore: cast_nullable_to_non_nullable
          : briefingUrl as String?,
      briefingTemplate: briefingTemplate == const $CopyWithPlaceholder()
          ? _value.briefingTemplate
          // ignore: cast_nullable_to_non_nullable
          : briefingTemplate as String?,
      items: items == const $CopyWithPlaceholder()
          ? _value.items
          // ignore: cast_nullable_to_non_nullable
          : items as List<RoutineStepRun>,
      nextCursor: nextCursor == const $CopyWithPlaceholder()
          ? _value.nextCursor
          // ignore: cast_nullable_to_non_nullable
          : nextCursor as String?,
    );
  }
}

extension $RoutineRunStepsPageCopyWith on RoutineRunStepsPage {
  /// Returns a callable class that can be used as follows: `instanceOfRoutineRunStepsPage.copyWith(...)` or like so:`instanceOfRoutineRunStepsPage.copyWith.fieldName(...)`.
  // ignore: library_private_types_in_public_api
  _$RoutineRunStepsPageCWProxy get copyWith =>
      _$RoutineRunStepsPageCWProxyImpl(this);
}

// **************************************************************************
// JsonSerializableGenerator
// **************************************************************************

RoutineRunStepsPage _$RoutineRunStepsPageFromJson(Map<String, dynamic> json) =>
    $checkedCreate(
      'RoutineRunStepsPage',
      json,
      ($checkedConvert) {
        $checkKeys(
          json,
          requiredKeys: const [
            'fire_id',
            'routine_id',
            'workflow_mode',
            'items',
          ],
        );
        final val = RoutineRunStepsPage(
          fireId: $checkedConvert('fire_id', (v) => v as String),
          routineId: $checkedConvert('routine_id', (v) => v as String),
          workflowMode: $checkedConvert(
            'workflow_mode',
            (v) => $enumDecode(_$RoutineRunStepsPageWorkflowModeEnumEnumMap, v),
          ),
          status: $checkedConvert('status', (v) => v as String?),
          briefingUrl: $checkedConvert('briefing_url', (v) => v as String?),
          briefingTemplate: $checkedConvert(
            'briefing_template',
            (v) => v as String?,
          ),
          items: $checkedConvert(
            'items',
            (v) => (v as List<dynamic>)
                .map((e) => RoutineStepRun.fromJson(e as Map<String, dynamic>))
                .toList(),
          ),
          nextCursor: $checkedConvert('next_cursor', (v) => v as String?),
        );
        return val;
      },
      fieldKeyMap: const {
        'fireId': 'fire_id',
        'routineId': 'routine_id',
        'workflowMode': 'workflow_mode',
        'briefingUrl': 'briefing_url',
        'briefingTemplate': 'briefing_template',
        'nextCursor': 'next_cursor',
      },
    );

Map<String, dynamic> _$RoutineRunStepsPageToJson(
  RoutineRunStepsPage instance,
) => <String, dynamic>{
  'fire_id': instance.fireId,
  'routine_id': instance.routineId,
  'workflow_mode':
      _$RoutineRunStepsPageWorkflowModeEnumEnumMap[instance.workflowMode]!,
  'status': ?instance.status,
  'briefing_url': ?instance.briefingUrl,
  'briefing_template': ?instance.briefingTemplate,
  'items': instance.items.map((e) => e.toJson()).toList(),
  'next_cursor': ?instance.nextCursor,
};

const _$RoutineRunStepsPageWorkflowModeEnumEnumMap = {
  RoutineRunStepsPageWorkflowModeEnum.single: 'single',
  RoutineRunStepsPageWorkflowModeEnum.dag: 'dag',
};
