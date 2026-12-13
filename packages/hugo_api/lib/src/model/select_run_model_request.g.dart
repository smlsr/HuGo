// GENERATED CODE - DO NOT MODIFY BY HAND

part of 'select_run_model_request.dart';

// **************************************************************************
// CopyWithGenerator
// **************************************************************************

abstract class _$SelectRunModelRequestCWProxy {
  SelectRunModelRequest conversationId(String? conversationId);

  SelectRunModelRequest selection(ModelSelection? selection);

  SelectRunModelRequest promptPayload(Map<String, Object?>? promptPayload);

  SelectRunModelRequest taskExcerpt(String? taskExcerpt);

  SelectRunModelRequest hints(PromptHints? hints);

  SelectRunModelRequest localCandidates(
    List<SelectionCandidate>? localCandidates,
  );

  SelectRunModelRequest stagePrompt(bool? stagePrompt);

  SelectRunModelRequest stageTtlSeconds(int? stageTtlSeconds);

  /// This function **does support** nullification of nullable fields. All `null` values passed to `non-nullable` fields will be ignored. You can also use `SelectRunModelRequest(...).copyWith.fieldName(...)` to override fields one at a time with nullification support.
  ///
  /// Usage
  /// ```dart
  /// SelectRunModelRequest(...).copyWith(id: 12, name: "My name")
  /// ````
  SelectRunModelRequest call({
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

/// Proxy class for `copyWith` functionality. This is a callable class and can be used as follows: `instanceOfSelectRunModelRequest.copyWith(...)`. Additionally contains functions for specific fields e.g. `instanceOfSelectRunModelRequest.copyWith.fieldName(...)`
class _$SelectRunModelRequestCWProxyImpl
    implements _$SelectRunModelRequestCWProxy {
  const _$SelectRunModelRequestCWProxyImpl(this._value);

  final SelectRunModelRequest _value;

  @override
  SelectRunModelRequest conversationId(String? conversationId) =>
      this(conversationId: conversationId);

  @override
  SelectRunModelRequest selection(ModelSelection? selection) =>
      this(selection: selection);

  @override
  SelectRunModelRequest promptPayload(Map<String, Object?>? promptPayload) =>
      this(promptPayload: promptPayload);

  @override
  SelectRunModelRequest taskExcerpt(String? taskExcerpt) =>
      this(taskExcerpt: taskExcerpt);

  @override
  SelectRunModelRequest hints(PromptHints? hints) => this(hints: hints);

  @override
  SelectRunModelRequest localCandidates(
    List<SelectionCandidate>? localCandidates,
  ) => this(localCandidates: localCandidates);

  @override
  SelectRunModelRequest stagePrompt(bool? stagePrompt) =>
      this(stagePrompt: stagePrompt);

  @override
  SelectRunModelRequest stageTtlSeconds(int? stageTtlSeconds) =>
      this(stageTtlSeconds: stageTtlSeconds);

  @override
  /// This function **does support** nullification of nullable fields. All `null` values passed to `non-nullable` fields will be ignored. You can also use `SelectRunModelRequest(...).copyWith.fieldName(...)` to override fields one at a time with nullification support.
  ///
  /// Usage
  /// ```dart
  /// SelectRunModelRequest(...).copyWith(id: 12, name: "My name")
  /// ````
  SelectRunModelRequest call({
    Object? conversationId = const $CopyWithPlaceholder(),
    Object? selection = const $CopyWithPlaceholder(),
    Object? promptPayload = const $CopyWithPlaceholder(),
    Object? taskExcerpt = const $CopyWithPlaceholder(),
    Object? hints = const $CopyWithPlaceholder(),
    Object? localCandidates = const $CopyWithPlaceholder(),
    Object? stagePrompt = const $CopyWithPlaceholder(),
    Object? stageTtlSeconds = const $CopyWithPlaceholder(),
  }) {
    return SelectRunModelRequest(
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

extension $SelectRunModelRequestCopyWith on SelectRunModelRequest {
  /// Returns a callable class that can be used as follows: `instanceOfSelectRunModelRequest.copyWith(...)` or like so:`instanceOfSelectRunModelRequest.copyWith.fieldName(...)`.
  // ignore: library_private_types_in_public_api
  _$SelectRunModelRequestCWProxy get copyWith =>
      _$SelectRunModelRequestCWProxyImpl(this);
}

// **************************************************************************
// JsonSerializableGenerator
// **************************************************************************

SelectRunModelRequest _$SelectRunModelRequestFromJson(
  Map<String, dynamic> json,
) => $checkedCreate(
  'SelectRunModelRequest',
  json,
  ($checkedConvert) {
    final val = SelectRunModelRequest(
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
    'conversationId': 'conversation_id',
    'promptPayload': 'prompt_payload',
    'taskExcerpt': 'task_excerpt',
    'localCandidates': 'local_candidates',
    'stagePrompt': 'stage_prompt',
    'stageTtlSeconds': 'stage_ttl_seconds',
  },
);

Map<String, dynamic> _$SelectRunModelRequestToJson(
  SelectRunModelRequest instance,
) => <String, dynamic>{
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
