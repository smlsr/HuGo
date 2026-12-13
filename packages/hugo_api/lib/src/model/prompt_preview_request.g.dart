// GENERATED CODE - DO NOT MODIFY BY HAND

part of 'prompt_preview_request.dart';

// **************************************************************************
// CopyWithGenerator
// **************************************************************************

abstract class _$PromptPreviewRequestCWProxy {
  PromptPreviewRequest botId(String botId);

  PromptPreviewRequest scenario(PromptScenario scenario);

  PromptPreviewRequest channelId(String? channelId);

  PromptPreviewRequest boardId(String? boardId);

  PromptPreviewRequest routineId(String? routineId);

  PromptPreviewRequest taskSlug(String? taskSlug);

  PromptPreviewRequest timezone(String? timezone);

  PromptPreviewRequest at(DateTime? at);

  PromptPreviewRequest sampleVars(Map<String, Object?>? sampleVars);

  PromptPreviewRequest draftOverrideIds(List<String>? draftOverrideIds);

  /// This function **does support** nullification of nullable fields. All `null` values passed to `non-nullable` fields will be ignored. You can also use `PromptPreviewRequest(...).copyWith.fieldName(...)` to override fields one at a time with nullification support.
  ///
  /// Usage
  /// ```dart
  /// PromptPreviewRequest(...).copyWith(id: 12, name: "My name")
  /// ````
  PromptPreviewRequest call({
    String botId,
    PromptScenario scenario,
    String? channelId,
    String? boardId,
    String? routineId,
    String? taskSlug,
    String? timezone,
    DateTime? at,
    Map<String, Object?>? sampleVars,
    List<String>? draftOverrideIds,
  });
}

/// Proxy class for `copyWith` functionality. This is a callable class and can be used as follows: `instanceOfPromptPreviewRequest.copyWith(...)`. Additionally contains functions for specific fields e.g. `instanceOfPromptPreviewRequest.copyWith.fieldName(...)`
class _$PromptPreviewRequestCWProxyImpl
    implements _$PromptPreviewRequestCWProxy {
  const _$PromptPreviewRequestCWProxyImpl(this._value);

  final PromptPreviewRequest _value;

  @override
  PromptPreviewRequest botId(String botId) => this(botId: botId);

  @override
  PromptPreviewRequest scenario(PromptScenario scenario) =>
      this(scenario: scenario);

  @override
  PromptPreviewRequest channelId(String? channelId) =>
      this(channelId: channelId);

  @override
  PromptPreviewRequest boardId(String? boardId) => this(boardId: boardId);

  @override
  PromptPreviewRequest routineId(String? routineId) =>
      this(routineId: routineId);

  @override
  PromptPreviewRequest taskSlug(String? taskSlug) => this(taskSlug: taskSlug);

  @override
  PromptPreviewRequest timezone(String? timezone) => this(timezone: timezone);

  @override
  PromptPreviewRequest at(DateTime? at) => this(at: at);

  @override
  PromptPreviewRequest sampleVars(Map<String, Object?>? sampleVars) =>
      this(sampleVars: sampleVars);

  @override
  PromptPreviewRequest draftOverrideIds(List<String>? draftOverrideIds) =>
      this(draftOverrideIds: draftOverrideIds);

  @override
  /// This function **does support** nullification of nullable fields. All `null` values passed to `non-nullable` fields will be ignored. You can also use `PromptPreviewRequest(...).copyWith.fieldName(...)` to override fields one at a time with nullification support.
  ///
  /// Usage
  /// ```dart
  /// PromptPreviewRequest(...).copyWith(id: 12, name: "My name")
  /// ````
  PromptPreviewRequest call({
    Object? botId = const $CopyWithPlaceholder(),
    Object? scenario = const $CopyWithPlaceholder(),
    Object? channelId = const $CopyWithPlaceholder(),
    Object? boardId = const $CopyWithPlaceholder(),
    Object? routineId = const $CopyWithPlaceholder(),
    Object? taskSlug = const $CopyWithPlaceholder(),
    Object? timezone = const $CopyWithPlaceholder(),
    Object? at = const $CopyWithPlaceholder(),
    Object? sampleVars = const $CopyWithPlaceholder(),
    Object? draftOverrideIds = const $CopyWithPlaceholder(),
  }) {
    return PromptPreviewRequest(
      botId: botId == const $CopyWithPlaceholder()
          ? _value.botId
          // ignore: cast_nullable_to_non_nullable
          : botId as String,
      scenario: scenario == const $CopyWithPlaceholder()
          ? _value.scenario
          // ignore: cast_nullable_to_non_nullable
          : scenario as PromptScenario,
      channelId: channelId == const $CopyWithPlaceholder()
          ? _value.channelId
          // ignore: cast_nullable_to_non_nullable
          : channelId as String?,
      boardId: boardId == const $CopyWithPlaceholder()
          ? _value.boardId
          // ignore: cast_nullable_to_non_nullable
          : boardId as String?,
      routineId: routineId == const $CopyWithPlaceholder()
          ? _value.routineId
          // ignore: cast_nullable_to_non_nullable
          : routineId as String?,
      taskSlug: taskSlug == const $CopyWithPlaceholder()
          ? _value.taskSlug
          // ignore: cast_nullable_to_non_nullable
          : taskSlug as String?,
      timezone: timezone == const $CopyWithPlaceholder()
          ? _value.timezone
          // ignore: cast_nullable_to_non_nullable
          : timezone as String?,
      at: at == const $CopyWithPlaceholder()
          ? _value.at
          // ignore: cast_nullable_to_non_nullable
          : at as DateTime?,
      sampleVars: sampleVars == const $CopyWithPlaceholder()
          ? _value.sampleVars
          // ignore: cast_nullable_to_non_nullable
          : sampleVars as Map<String, Object?>?,
      draftOverrideIds: draftOverrideIds == const $CopyWithPlaceholder()
          ? _value.draftOverrideIds
          // ignore: cast_nullable_to_non_nullable
          : draftOverrideIds as List<String>?,
    );
  }
}

extension $PromptPreviewRequestCopyWith on PromptPreviewRequest {
  /// Returns a callable class that can be used as follows: `instanceOfPromptPreviewRequest.copyWith(...)` or like so:`instanceOfPromptPreviewRequest.copyWith.fieldName(...)`.
  // ignore: library_private_types_in_public_api
  _$PromptPreviewRequestCWProxy get copyWith =>
      _$PromptPreviewRequestCWProxyImpl(this);
}

// **************************************************************************
// JsonSerializableGenerator
// **************************************************************************

PromptPreviewRequest _$PromptPreviewRequestFromJson(
  Map<String, dynamic> json,
) => $checkedCreate(
  'PromptPreviewRequest',
  json,
  ($checkedConvert) {
    $checkKeys(json, requiredKeys: const ['bot_id', 'scenario']);
    final val = PromptPreviewRequest(
      botId: $checkedConvert('bot_id', (v) => v as String),
      scenario: $checkedConvert(
        'scenario',
        (v) => $enumDecode(_$PromptScenarioEnumMap, v),
      ),
      channelId: $checkedConvert('channel_id', (v) => v as String?),
      boardId: $checkedConvert('board_id', (v) => v as String?),
      routineId: $checkedConvert('routine_id', (v) => v as String?),
      taskSlug: $checkedConvert('task_slug', (v) => v as String?),
      timezone: $checkedConvert('timezone', (v) => v as String?),
      at: $checkedConvert(
        'at',
        (v) => v == null ? null : DateTime.parse(v as String),
      ),
      sampleVars: $checkedConvert(
        'sample_vars',
        (v) => v as Map<String, dynamic>?,
      ),
      draftOverrideIds: $checkedConvert(
        'draft_override_ids',
        (v) => (v as List<dynamic>?)?.map((e) => e as String).toList(),
      ),
    );
    return val;
  },
  fieldKeyMap: const {
    'botId': 'bot_id',
    'channelId': 'channel_id',
    'boardId': 'board_id',
    'routineId': 'routine_id',
    'taskSlug': 'task_slug',
    'sampleVars': 'sample_vars',
    'draftOverrideIds': 'draft_override_ids',
  },
);

Map<String, dynamic> _$PromptPreviewRequestToJson(
  PromptPreviewRequest instance,
) => <String, dynamic>{
  'bot_id': instance.botId,
  'scenario': _$PromptScenarioEnumMap[instance.scenario]!,
  'channel_id': ?instance.channelId,
  'board_id': ?instance.boardId,
  'routine_id': ?instance.routineId,
  'task_slug': ?instance.taskSlug,
  'timezone': ?instance.timezone,
  'at': ?instance.at?.toIso8601String(),
  'sample_vars': ?instance.sampleVars,
  'draft_override_ids': ?instance.draftOverrideIds,
};

const _$PromptScenarioEnumMap = {
  PromptScenario.chat: 'chat',
  PromptScenario.channel: 'channel',
  PromptScenario.board: 'board',
  PromptScenario.directMessage: 'direct_message',
  PromptScenario.routine: 'routine',
  PromptScenario.checkBack: 'check_back',
  PromptScenario.webhook: 'webhook',
  PromptScenario.assignment: 'assignment',
};
