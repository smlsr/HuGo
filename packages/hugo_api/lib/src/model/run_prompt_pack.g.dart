// GENERATED CODE - DO NOT MODIFY BY HAND

part of 'run_prompt_pack.dart';

// **************************************************************************
// CopyWithGenerator
// **************************************************************************

abstract class _$RunPromptPackCWProxy {
  RunPromptPack runId(String runId);

  RunPromptPack botId(String? botId);

  RunPromptPack packSha(String packSha);

  RunPromptPack assembledAt(DateTime? assembledAt);

  RunPromptPack timezone(String? timezone);

  RunPromptPack scenario(PromptScenario? scenario);

  RunPromptPack blocks(List<PromptBlock> blocks);

  RunPromptPack stages(List<PipelineStageTrace>? stages);

  RunPromptPack sideCalls(List<PromptSideCallTrace>? sideCalls);

  /// This function **does support** nullification of nullable fields. All `null` values passed to `non-nullable` fields will be ignored. You can also use `RunPromptPack(...).copyWith.fieldName(...)` to override fields one at a time with nullification support.
  ///
  /// Usage
  /// ```dart
  /// RunPromptPack(...).copyWith(id: 12, name: "My name")
  /// ````
  RunPromptPack call({
    String runId,
    String? botId,
    String packSha,
    DateTime? assembledAt,
    String? timezone,
    PromptScenario? scenario,
    List<PromptBlock> blocks,
    List<PipelineStageTrace>? stages,
    List<PromptSideCallTrace>? sideCalls,
  });
}

/// Proxy class for `copyWith` functionality. This is a callable class and can be used as follows: `instanceOfRunPromptPack.copyWith(...)`. Additionally contains functions for specific fields e.g. `instanceOfRunPromptPack.copyWith.fieldName(...)`
class _$RunPromptPackCWProxyImpl implements _$RunPromptPackCWProxy {
  const _$RunPromptPackCWProxyImpl(this._value);

  final RunPromptPack _value;

  @override
  RunPromptPack runId(String runId) => this(runId: runId);

  @override
  RunPromptPack botId(String? botId) => this(botId: botId);

  @override
  RunPromptPack packSha(String packSha) => this(packSha: packSha);

  @override
  RunPromptPack assembledAt(DateTime? assembledAt) =>
      this(assembledAt: assembledAt);

  @override
  RunPromptPack timezone(String? timezone) => this(timezone: timezone);

  @override
  RunPromptPack scenario(PromptScenario? scenario) => this(scenario: scenario);

  @override
  RunPromptPack blocks(List<PromptBlock> blocks) => this(blocks: blocks);

  @override
  RunPromptPack stages(List<PipelineStageTrace>? stages) =>
      this(stages: stages);

  @override
  RunPromptPack sideCalls(List<PromptSideCallTrace>? sideCalls) =>
      this(sideCalls: sideCalls);

  @override
  /// This function **does support** nullification of nullable fields. All `null` values passed to `non-nullable` fields will be ignored. You can also use `RunPromptPack(...).copyWith.fieldName(...)` to override fields one at a time with nullification support.
  ///
  /// Usage
  /// ```dart
  /// RunPromptPack(...).copyWith(id: 12, name: "My name")
  /// ````
  RunPromptPack call({
    Object? runId = const $CopyWithPlaceholder(),
    Object? botId = const $CopyWithPlaceholder(),
    Object? packSha = const $CopyWithPlaceholder(),
    Object? assembledAt = const $CopyWithPlaceholder(),
    Object? timezone = const $CopyWithPlaceholder(),
    Object? scenario = const $CopyWithPlaceholder(),
    Object? blocks = const $CopyWithPlaceholder(),
    Object? stages = const $CopyWithPlaceholder(),
    Object? sideCalls = const $CopyWithPlaceholder(),
  }) {
    return RunPromptPack(
      runId: runId == const $CopyWithPlaceholder()
          ? _value.runId
          // ignore: cast_nullable_to_non_nullable
          : runId as String,
      botId: botId == const $CopyWithPlaceholder()
          ? _value.botId
          // ignore: cast_nullable_to_non_nullable
          : botId as String?,
      packSha: packSha == const $CopyWithPlaceholder()
          ? _value.packSha
          // ignore: cast_nullable_to_non_nullable
          : packSha as String,
      assembledAt: assembledAt == const $CopyWithPlaceholder()
          ? _value.assembledAt
          // ignore: cast_nullable_to_non_nullable
          : assembledAt as DateTime?,
      timezone: timezone == const $CopyWithPlaceholder()
          ? _value.timezone
          // ignore: cast_nullable_to_non_nullable
          : timezone as String?,
      scenario: scenario == const $CopyWithPlaceholder()
          ? _value.scenario
          // ignore: cast_nullable_to_non_nullable
          : scenario as PromptScenario?,
      blocks: blocks == const $CopyWithPlaceholder()
          ? _value.blocks
          // ignore: cast_nullable_to_non_nullable
          : blocks as List<PromptBlock>,
      stages: stages == const $CopyWithPlaceholder()
          ? _value.stages
          // ignore: cast_nullable_to_non_nullable
          : stages as List<PipelineStageTrace>?,
      sideCalls: sideCalls == const $CopyWithPlaceholder()
          ? _value.sideCalls
          // ignore: cast_nullable_to_non_nullable
          : sideCalls as List<PromptSideCallTrace>?,
    );
  }
}

extension $RunPromptPackCopyWith on RunPromptPack {
  /// Returns a callable class that can be used as follows: `instanceOfRunPromptPack.copyWith(...)` or like so:`instanceOfRunPromptPack.copyWith.fieldName(...)`.
  // ignore: library_private_types_in_public_api
  _$RunPromptPackCWProxy get copyWith => _$RunPromptPackCWProxyImpl(this);
}

// **************************************************************************
// JsonSerializableGenerator
// **************************************************************************

RunPromptPack _$RunPromptPackFromJson(Map<String, dynamic> json) =>
    $checkedCreate(
      'RunPromptPack',
      json,
      ($checkedConvert) {
        $checkKeys(json, requiredKeys: const ['run_id', 'pack_sha', 'blocks']);
        final val = RunPromptPack(
          runId: $checkedConvert('run_id', (v) => v as String),
          botId: $checkedConvert('bot_id', (v) => v as String?),
          packSha: $checkedConvert('pack_sha', (v) => v as String),
          assembledAt: $checkedConvert(
            'assembled_at',
            (v) => v == null ? null : DateTime.parse(v as String),
          ),
          timezone: $checkedConvert('timezone', (v) => v as String?),
          scenario: $checkedConvert(
            'scenario',
            (v) => $enumDecodeNullable(_$PromptScenarioEnumMap, v),
          ),
          blocks: $checkedConvert(
            'blocks',
            (v) => (v as List<dynamic>)
                .map((e) => PromptBlock.fromJson(e as Map<String, dynamic>))
                .toList(),
          ),
          stages: $checkedConvert(
            'stages',
            (v) => (v as List<dynamic>?)
                ?.map(
                  (e) => PipelineStageTrace.fromJson(e as Map<String, dynamic>),
                )
                .toList(),
          ),
          sideCalls: $checkedConvert(
            'side_calls',
            (v) => (v as List<dynamic>?)
                ?.map(
                  (e) =>
                      PromptSideCallTrace.fromJson(e as Map<String, dynamic>),
                )
                .toList(),
          ),
        );
        return val;
      },
      fieldKeyMap: const {
        'runId': 'run_id',
        'botId': 'bot_id',
        'packSha': 'pack_sha',
        'assembledAt': 'assembled_at',
        'sideCalls': 'side_calls',
      },
    );

Map<String, dynamic> _$RunPromptPackToJson(RunPromptPack instance) =>
    <String, dynamic>{
      'run_id': instance.runId,
      'bot_id': ?instance.botId,
      'pack_sha': instance.packSha,
      'assembled_at': ?instance.assembledAt?.toIso8601String(),
      'timezone': ?instance.timezone,
      'scenario': ?_$PromptScenarioEnumMap[instance.scenario],
      'blocks': instance.blocks.map((e) => e.toJson()).toList(),
      'stages': ?instance.stages?.map((e) => e.toJson()).toList(),
      'side_calls': ?instance.sideCalls?.map((e) => e.toJson()).toList(),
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
