// GENERATED CODE - DO NOT MODIFY BY HAND

part of 'select_inference_model_request.dart';

// **************************************************************************
// CopyWithGenerator
// **************************************************************************

abstract class _$SelectInferenceModelRequestCWProxy {
  SelectInferenceModelRequest botId(String? botId);

  SelectInferenceModelRequest conversationId(String? conversationId);

  SelectInferenceModelRequest selection(ModelSelection? selection);

  SelectInferenceModelRequest promptPayload(
    Map<String, Object?>? promptPayload,
  );

  SelectInferenceModelRequest taskExcerpt(String? taskExcerpt);

  SelectInferenceModelRequest hints(PromptHints? hints);

  SelectInferenceModelRequest localCandidates(
    List<SelectionCandidate>? localCandidates,
  );

  SelectInferenceModelRequest stagePrompt(bool? stagePrompt);

  SelectInferenceModelRequest stageTtlSeconds(int? stageTtlSeconds);

  /// This function **does support** nullification of nullable fields. All `null` values passed to `non-nullable` fields will be ignored. You can also use `SelectInferenceModelRequest(...).copyWith.fieldName(...)` to override fields one at a time with nullification support.
  ///
  /// Usage
  /// ```dart
  /// SelectInferenceModelRequest(...).copyWith(id: 12, name: "My name")
  /// ````
  SelectInferenceModelRequest call({
    String? botId,
    String? conversationId,
    ModelSelection? selection,
    Map<String, Object?>? promptPayload,
    String? taskExcerpt,
    PromptHints? hints,
    List<SelectionCandidate>? localCandidates,
    bool? stagePrompt,
    int? stageTtlSeconds,
  });
}

/// Proxy class for `copyWith` functionality. This is a callable class and can be used as follows: `instanceOfSelectInferenceModelRequest.copyWith(...)`. Additionally contains functions for specific fields e.g. `instanceOfSelectInferenceModelRequest.copyWith.fieldName(...)`
class _$SelectInferenceModelRequestCWProxyImpl
    implements _$SelectInferenceModelRequestCWProxy {
  const _$SelectInferenceModelRequestCWProxyImpl(this._value);

  final SelectInferenceModelRequest _value;

  @override
  SelectInferenceModelRequest botId(String? botId) => this(botId: botId);

  @override
  SelectInferenceModelRequest conversationId(String? conversationId) =>
      this(conversationId: conversationId);

  @override
  SelectInferenceModelRequest selection(ModelSelection? selection) =>
      this(selection: selection);

  @override
  SelectInferenceModelRequest promptPayload(
    Map<String, Object?>? promptPayload,
  ) => this(promptPayload: promptPayload);

  @override
  SelectInferenceModelRequest taskExcerpt(String? taskExcerpt) =>
      this(taskExcerpt: taskExcerpt);

  @override
  SelectInferenceModelRequest hints(PromptHints? hints) => this(hints: hints);

  @override
  SelectInferenceModelRequest localCandidates(
    List<SelectionCandidate>? localCandidates,
  ) => this(localCandidates: localCandidates);

  @override
  SelectInferenceModelRequest stagePrompt(bool? stagePrompt) =>
      this(stagePrompt: stagePrompt);

  @override
  SelectInferenceModelRequest stageTtlSeconds(int? stageTtlSeconds) =>
      this(stageTtlSeconds: stageTtlSeconds);

  @override
  /// This function **does support** nullification of nullable fields. All `null` values passed to `non-nullable` fields will be ignored. You can also use `SelectInferenceModelRequest(...).copyWith.fieldName(...)` to override fields one at a time with nullification support.
  ///
  /// Usage
  /// ```dart
  /// SelectInferenceModelRequest(...).copyWith(id: 12, name: "My name")
  /// ````
  SelectInferenceModelRequest call({
    Object? botId = const $CopyWithPlaceholder(),
    Object? conversationId = const $CopyWithPlaceholder(),
    Object? selection = const $CopyWithPlaceholder(),
    Object? promptPayload = const $CopyWithPlaceholder(),
    Object? taskExcerpt = const $CopyWithPlaceholder(),
    Object? hints = const $CopyWithPlaceholder(),
    Object? localCandidates = const $CopyWithPlaceholder(),
    Object? stagePrompt = const $CopyWithPlaceholder(),
    Object? stageTtlSeconds = const $CopyWithPlaceholder(),
  }) {
    return SelectInferenceModelRequest(
      botId: botId == const $CopyWithPlaceholder()
          ? _value.botId
          // ignore: cast_nullable_to_non_nullable
          : botId as String?,
      conversationId: conversationId == const $CopyWithPlaceholder()
          ? _value.conversationId
          // ignore: cast_nullable_to_non_nullable
          : conversationId as String?,
      selection: selection == const $CopyWithPlaceholder()
          ? _value.selection
          // ignore: cast_nullable_to_non_nullable
          : selection as ModelSelection?,
      promptPayload: promptPayload == const $CopyWithPlaceholder()
          ? _value.promptPayload
          // ignore: cast_nullable_to_non_nullable
          : promptPayload as Map<String, Object?>?,
      taskExcerpt: taskExcerpt == const $CopyWithPlaceholder()
          ? _value.taskExcerpt
          // ignore: cast_nullable_to_non_nullable
          : taskExcerpt as String?,
      hints: hints == const $CopyWithPlaceholder()
          ? _value.hints
          // ignore: cast_nullable_to_non_nullable
          : hints as PromptHints?,
      localCandidates: localCandidates == const $CopyWithPlaceholder()
          ? _value.localCandidates
          // ignore: cast_nullable_to_non_nullable
          : localCandidates as List<SelectionCandidate>?,
      stagePrompt: stagePrompt == const $CopyWithPlaceholder()
          ? _value.stagePrompt
          // ignore: cast_nullable_to_non_nullable
          : stagePrompt as bool?,
      stageTtlSeconds: stageTtlSeconds == const $CopyWithPlaceholder()
          ? _value.stageTtlSeconds
          // ignore: cast_nullable_to_non_nullable
          : stageTtlSeconds as int?,
    );
  }
}

extension $SelectInferenceModelRequestCopyWith on SelectInferenceModelRequest {
  /// Returns a callable class that can be used as follows: `instanceOfSelectInferenceModelRequest.copyWith(...)` or like so:`instanceOfSelectInferenceModelRequest.copyWith.fieldName(...)`.
  // ignore: library_private_types_in_public_api
  _$SelectInferenceModelRequestCWProxy get copyWith =>
      _$SelectInferenceModelRequestCWProxyImpl(this);
}

// **************************************************************************
// JsonSerializableGenerator
// **************************************************************************

SelectInferenceModelRequest _$SelectInferenceModelRequestFromJson(
  Map<String, dynamic> json,
) => $checkedCreate(
  'SelectInferenceModelRequest',
  json,
  ($checkedConvert) {
    final val = SelectInferenceModelRequest(
      botId: $checkedConvert('bot_id', (v) => v as String?),
      conversationId: $checkedConvert('conversation_id', (v) => v as String?),
      selection: $checkedConvert(
        'selection',
        (v) => v == null
            ? null
            : ModelSelection.fromJson(v as Map<String, dynamic>),
      ),
      promptPayload: $checkedConvert(
        'prompt_payload',
        (v) => v as Map<String, dynamic>?,
      ),
      taskExcerpt: $checkedConvert('task_excerpt', (v) => v as String?),
      hints: $checkedConvert(
        'hints',
        (v) =>
            v == null ? null : PromptHints.fromJson(v as Map<String, dynamic>),
      ),
      localCandidates: $checkedConvert(
        'local_candidates',
        (v) => (v as List<dynamic>?)
            ?.map((e) => SelectionCandidate.fromJson(e as Map<String, dynamic>))
            .toList(),
      ),
      stagePrompt: $checkedConvert('stage_prompt', (v) => v as bool?),
      stageTtlSeconds: $checkedConvert(
        'stage_ttl_seconds',
        (v) => (v as num?)?.toInt(),
      ),
    );
    return val;
  },
  fieldKeyMap: const {
    'botId': 'bot_id',
    'conversationId': 'conversation_id',
    'promptPayload': 'prompt_payload',
    'taskExcerpt': 'task_excerpt',
    'localCandidates': 'local_candidates',
    'stagePrompt': 'stage_prompt',
    'stageTtlSeconds': 'stage_ttl_seconds',
  },
);

Map<String, dynamic> _$SelectInferenceModelRequestToJson(
  SelectInferenceModelRequest instance,
) => <String, dynamic>{
  'bot_id': ?instance.botId,
  'conversation_id': ?instance.conversationId,
  'selection': ?instance.selection?.toJson(),
  'prompt_payload': ?instance.promptPayload,
  'task_excerpt': ?instance.taskExcerpt,
  'hints': ?instance.hints?.toJson(),
  'local_candidates': ?instance.localCandidates
      ?.map((e) => e.toJson())
      .toList(),
  'stage_prompt': ?instance.stagePrompt,
  'stage_ttl_seconds': ?instance.stageTtlSeconds,
};
