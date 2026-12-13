// GENERATED CODE - DO NOT MODIFY BY HAND

part of 'pipeline_stage_trace.dart';

// **************************************************************************
// CopyWithGenerator
// **************************************************************************

abstract class _$PipelineStageTraceCWProxy {
  PipelineStageTrace stage(PromptStage stage);

  PipelineStageTrace outcome(PipelineOutcome outcome);

  PipelineStageTrace latencyMs(int? latencyMs);

  /// This function **does support** nullification of nullable fields. All `null` values passed to `non-nullable` fields will be ignored. You can also use `PipelineStageTrace(...).copyWith.fieldName(...)` to override fields one at a time with nullification support.
  ///
  /// Usage
  /// ```dart
  /// PipelineStageTrace(...).copyWith(id: 12, name: "My name")
  /// ````
  PipelineStageTrace call({
    PromptStage stage,
    PipelineOutcome outcome,
    int? latencyMs,
  });
}

/// Proxy class for `copyWith` functionality. This is a callable class and can be used as follows: `instanceOfPipelineStageTrace.copyWith(...)`. Additionally contains functions for specific fields e.g. `instanceOfPipelineStageTrace.copyWith.fieldName(...)`
class _$PipelineStageTraceCWProxyImpl implements _$PipelineStageTraceCWProxy {
  const _$PipelineStageTraceCWProxyImpl(this._value);

  final PipelineStageTrace _value;

  @override
  PipelineStageTrace stage(PromptStage stage) => this(stage: stage);

  @override
  PipelineStageTrace outcome(PipelineOutcome outcome) => this(outcome: outcome);

  @override
  PipelineStageTrace latencyMs(int? latencyMs) => this(latencyMs: latencyMs);

  @override
  /// This function **does support** nullification of nullable fields. All `null` values passed to `non-nullable` fields will be ignored. You can also use `PipelineStageTrace(...).copyWith.fieldName(...)` to override fields one at a time with nullification support.
  ///
  /// Usage
  /// ```dart
  /// PipelineStageTrace(...).copyWith(id: 12, name: "My name")
  /// ````
  PipelineStageTrace call({
    Object? stage = const $CopyWithPlaceholder(),
    Object? outcome = const $CopyWithPlaceholder(),
    Object? latencyMs = const $CopyWithPlaceholder(),
  }) {
    return PipelineStageTrace(
      stage: stage == const $CopyWithPlaceholder()
          ? _value.stage
          // ignore: cast_nullable_to_non_nullable
          : stage as PromptStage,
      outcome: outcome == const $CopyWithPlaceholder()
          ? _value.outcome
          // ignore: cast_nullable_to_non_nullable
          : outcome as PipelineOutcome,
      latencyMs: latencyMs == const $CopyWithPlaceholder()
          ? _value.latencyMs
          // ignore: cast_nullable_to_non_nullable
          : latencyMs as int?,
    );
  }
}

extension $PipelineStageTraceCopyWith on PipelineStageTrace {
  /// Returns a callable class that can be used as follows: `instanceOfPipelineStageTrace.copyWith(...)` or like so:`instanceOfPipelineStageTrace.copyWith.fieldName(...)`.
  // ignore: library_private_types_in_public_api
  _$PipelineStageTraceCWProxy get copyWith =>
      _$PipelineStageTraceCWProxyImpl(this);
}

// **************************************************************************
// JsonSerializableGenerator
// **************************************************************************

PipelineStageTrace _$PipelineStageTraceFromJson(Map<String, dynamic> json) =>
    $checkedCreate('PipelineStageTrace', json, ($checkedConvert) {
      $checkKeys(json, requiredKeys: const ['stage', 'outcome']);
      final val = PipelineStageTrace(
        stage: $checkedConvert(
          'stage',
          (v) => $enumDecode(_$PromptStageEnumMap, v),
        ),
        outcome: $checkedConvert(
          'outcome',
          (v) => $enumDecode(_$PipelineOutcomeEnumMap, v),
        ),
        latencyMs: $checkedConvert('latency_ms', (v) => (v as num?)?.toInt()),
      );
      return val;
    }, fieldKeyMap: const {'latencyMs': 'latency_ms'});

Map<String, dynamic> _$PipelineStageTraceToJson(PipelineStageTrace instance) =>
    <String, dynamic>{
      'stage': _$PromptStageEnumMap[instance.stage]!,
      'outcome': _$PipelineOutcomeEnumMap[instance.outcome]!,
      'latency_ms': ?instance.latencyMs,
    };

const _$PromptStageEnumMap = {
  PromptStage.admit: 'admit',
  PromptStage.route: 'route',
  PromptStage.precheck: 'precheck',
  PromptStage.hydrate: 'hydrate',
  PromptStage.assemble: 'assemble',
  PromptStage.act: 'act',
  PromptStage.compact: 'compact',
  PromptStage.settle: 'settle',
  PromptStage.deliver: 'deliver',
  PromptStage.learn: 'learn',
};

const _$PipelineOutcomeEnumMap = {
  PipelineOutcome.ok: 'ok',
  PipelineOutcome.skipped: 'skipped',
  PipelineOutcome.fallback: 'fallback',
  PipelineOutcome.repaired: 'repaired',
  PipelineOutcome.failed: 'failed',
  PipelineOutcome.circuitOpen: 'circuit_open',
  PipelineOutcome.budgetExhausted: 'budget_exhausted',
};
