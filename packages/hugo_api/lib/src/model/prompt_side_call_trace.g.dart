// GENERATED CODE - DO NOT MODIFY BY HAND

part of 'prompt_side_call_trace.dart';

// **************************************************************************
// CopyWithGenerator
// **************************************************************************

abstract class _$PromptSideCallTraceCWProxy {
  PromptSideCallTrace slotId(String slotId);

  PromptSideCallTrace modelRef(String? modelRef);

  PromptSideCallTrace outcome(PipelineOutcome outcome);

  PromptSideCallTrace latencyMs(int? latencyMs);

  PromptSideCallTrace inputTokens(int? inputTokens);

  PromptSideCallTrace outputTokens(int? outputTokens);

  /// This function **does support** nullification of nullable fields. All `null` values passed to `non-nullable` fields will be ignored. You can also use `PromptSideCallTrace(...).copyWith.fieldName(...)` to override fields one at a time with nullification support.
  ///
  /// Usage
  /// ```dart
  /// PromptSideCallTrace(...).copyWith(id: 12, name: "My name")
  /// ````
  PromptSideCallTrace call({
    String slotId,
    String? modelRef,
    PipelineOutcome outcome,
    int? latencyMs,
    int? inputTokens,
    int? outputTokens,
  });
}

/// Proxy class for `copyWith` functionality. This is a callable class and can be used as follows: `instanceOfPromptSideCallTrace.copyWith(...)`. Additionally contains functions for specific fields e.g. `instanceOfPromptSideCallTrace.copyWith.fieldName(...)`
class _$PromptSideCallTraceCWProxyImpl implements _$PromptSideCallTraceCWProxy {
  const _$PromptSideCallTraceCWProxyImpl(this._value);

  final PromptSideCallTrace _value;

  @override
  PromptSideCallTrace slotId(String slotId) => this(slotId: slotId);

  @override
  PromptSideCallTrace modelRef(String? modelRef) => this(modelRef: modelRef);

  @override
  PromptSideCallTrace outcome(PipelineOutcome outcome) =>
      this(outcome: outcome);

  @override
  PromptSideCallTrace latencyMs(int? latencyMs) => this(latencyMs: latencyMs);

  @override
  PromptSideCallTrace inputTokens(int? inputTokens) =>
      this(inputTokens: inputTokens);

  @override
  PromptSideCallTrace outputTokens(int? outputTokens) =>
      this(outputTokens: outputTokens);

  @override
  /// This function **does support** nullification of nullable fields. All `null` values passed to `non-nullable` fields will be ignored. You can also use `PromptSideCallTrace(...).copyWith.fieldName(...)` to override fields one at a time with nullification support.
  ///
  /// Usage
  /// ```dart
  /// PromptSideCallTrace(...).copyWith(id: 12, name: "My name")
  /// ````
  PromptSideCallTrace call({
    Object? slotId = const $CopyWithPlaceholder(),
    Object? modelRef = const $CopyWithPlaceholder(),
    Object? outcome = const $CopyWithPlaceholder(),
    Object? latencyMs = const $CopyWithPlaceholder(),
    Object? inputTokens = const $CopyWithPlaceholder(),
    Object? outputTokens = const $CopyWithPlaceholder(),
  }) {
    return PromptSideCallTrace(
      slotId: slotId == const $CopyWithPlaceholder()
          ? _value.slotId
          // ignore: cast_nullable_to_non_nullable
          : slotId as String,
      modelRef: modelRef == const $CopyWithPlaceholder()
          ? _value.modelRef
          // ignore: cast_nullable_to_non_nullable
          : modelRef as String?,
      outcome: outcome == const $CopyWithPlaceholder()
          ? _value.outcome
          // ignore: cast_nullable_to_non_nullable
          : outcome as PipelineOutcome,
      latencyMs: latencyMs == const $CopyWithPlaceholder()
          ? _value.latencyMs
          // ignore: cast_nullable_to_non_nullable
          : latencyMs as int?,
      inputTokens: inputTokens == const $CopyWithPlaceholder()
          ? _value.inputTokens
          // ignore: cast_nullable_to_non_nullable
          : inputTokens as int?,
      outputTokens: outputTokens == const $CopyWithPlaceholder()
          ? _value.outputTokens
          // ignore: cast_nullable_to_non_nullable
          : outputTokens as int?,
    );
  }
}

extension $PromptSideCallTraceCopyWith on PromptSideCallTrace {
  /// Returns a callable class that can be used as follows: `instanceOfPromptSideCallTrace.copyWith(...)` or like so:`instanceOfPromptSideCallTrace.copyWith.fieldName(...)`.
  // ignore: library_private_types_in_public_api
  _$PromptSideCallTraceCWProxy get copyWith =>
      _$PromptSideCallTraceCWProxyImpl(this);
}

// **************************************************************************
// JsonSerializableGenerator
// **************************************************************************

PromptSideCallTrace _$PromptSideCallTraceFromJson(Map<String, dynamic> json) =>
    $checkedCreate(
      'PromptSideCallTrace',
      json,
      ($checkedConvert) {
        $checkKeys(json, requiredKeys: const ['slot_id', 'outcome']);
        final val = PromptSideCallTrace(
          slotId: $checkedConvert('slot_id', (v) => v as String),
          modelRef: $checkedConvert('model_ref', (v) => v as String?),
          outcome: $checkedConvert(
            'outcome',
            (v) => $enumDecode(_$PipelineOutcomeEnumMap, v),
          ),
          latencyMs: $checkedConvert('latency_ms', (v) => (v as num?)?.toInt()),
          inputTokens: $checkedConvert(
            'input_tokens',
            (v) => (v as num?)?.toInt(),
          ),
          outputTokens: $checkedConvert(
            'output_tokens',
            (v) => (v as num?)?.toInt(),
          ),
        );
        return val;
      },
      fieldKeyMap: const {
        'slotId': 'slot_id',
        'modelRef': 'model_ref',
        'latencyMs': 'latency_ms',
        'inputTokens': 'input_tokens',
        'outputTokens': 'output_tokens',
      },
    );

Map<String, dynamic> _$PromptSideCallTraceToJson(
  PromptSideCallTrace instance,
) => <String, dynamic>{
  'slot_id': instance.slotId,
  'model_ref': ?instance.modelRef,
  'outcome': _$PipelineOutcomeEnumMap[instance.outcome]!,
  'latency_ms': ?instance.latencyMs,
  'input_tokens': ?instance.inputTokens,
  'output_tokens': ?instance.outputTokens,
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
