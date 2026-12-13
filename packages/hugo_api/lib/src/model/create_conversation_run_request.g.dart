// GENERATED CODE - DO NOT MODIFY BY HAND

part of 'create_conversation_run_request.dart';

// **************************************************************************
// CopyWithGenerator
// **************************************************************************

abstract class _$CreateConversationRunRequestCWProxy {
  CreateConversationRunRequest selectionId(String? selectionId);

  CreateConversationRunRequest promptPayload(
    Map<String, Object?>? promptPayload,
  );

  CreateConversationRunRequest blocks(List<RunMessageBlock>? blocks);

  CreateConversationRunRequest text(String? text);

  CreateConversationRunRequest selection(ModelSelection? selection);

  CreateConversationRunRequest origin(
    CreateConversationRunRequestOriginEnum? origin,
  );

  CreateConversationRunRequest parentRun(String? parentRun);

  CreateConversationRunRequest hints(PromptHints? hints);

  CreateConversationRunRequest localCandidates(
    List<SelectionCandidate>? localCandidates,
  );

  /// This function **does support** nullification of nullable fields. All `null` values passed to `non-nullable` fields will be ignored. You can also use `CreateConversationRunRequest(...).copyWith.fieldName(...)` to override fields one at a time with nullification support.
  ///
  /// Usage
  /// ```dart
  /// CreateConversationRunRequest(...).copyWith(id: 12, name: "My name")
  /// ````
  CreateConversationRunRequest call({
    String? selectionId,
    Map<String, Object?>? promptPayload,
    List<RunMessageBlock>? blocks,
    String? text,
    ModelSelection? selection,
    CreateConversationRunRequestOriginEnum? origin,
    String? parentRun,
    PromptHints? hints,
    List<SelectionCandidate>? localCandidates,
  });
}

/// Proxy class for `copyWith` functionality. This is a callable class and can be used as follows: `instanceOfCreateConversationRunRequest.copyWith(...)`. Additionally contains functions for specific fields e.g. `instanceOfCreateConversationRunRequest.copyWith.fieldName(...)`
class _$CreateConversationRunRequestCWProxyImpl
    implements _$CreateConversationRunRequestCWProxy {
  const _$CreateConversationRunRequestCWProxyImpl(this._value);

  final CreateConversationRunRequest _value;

  @override
  CreateConversationRunRequest selectionId(String? selectionId) =>
      this(selectionId: selectionId);

  @override
  CreateConversationRunRequest promptPayload(
    Map<String, Object?>? promptPayload,
  ) => this(promptPayload: promptPayload);

  @override
  CreateConversationRunRequest blocks(List<RunMessageBlock>? blocks) =>
      this(blocks: blocks);

  @override
  CreateConversationRunRequest text(String? text) => this(text: text);

  @override
  CreateConversationRunRequest selection(ModelSelection? selection) =>
      this(selection: selection);

  @override
  CreateConversationRunRequest origin(
    CreateConversationRunRequestOriginEnum? origin,
  ) => this(origin: origin);

  @override
  CreateConversationRunRequest parentRun(String? parentRun) =>
      this(parentRun: parentRun);

  @override
  CreateConversationRunRequest hints(PromptHints? hints) => this(hints: hints);

  @override
  CreateConversationRunRequest localCandidates(
    List<SelectionCandidate>? localCandidates,
  ) => this(localCandidates: localCandidates);

  @override
  /// This function **does support** nullification of nullable fields. All `null` values passed to `non-nullable` fields will be ignored. You can also use `CreateConversationRunRequest(...).copyWith.fieldName(...)` to override fields one at a time with nullification support.
  ///
  /// Usage
  /// ```dart
  /// CreateConversationRunRequest(...).copyWith(id: 12, name: "My name")
  /// ````
  CreateConversationRunRequest call({
    Object? selectionId = const $CopyWithPlaceholder(),
    Object? promptPayload = const $CopyWithPlaceholder(),
    Object? blocks = const $CopyWithPlaceholder(),
    Object? text = const $CopyWithPlaceholder(),
    Object? selection = const $CopyWithPlaceholder(),
    Object? origin = const $CopyWithPlaceholder(),
    Object? parentRun = const $CopyWithPlaceholder(),
    Object? hints = const $CopyWithPlaceholder(),
    Object? localCandidates = const $CopyWithPlaceholder(),
  }) {
    return CreateConversationRunRequest(
      selectionId: selectionId == const $CopyWithPlaceholder()
          ? _value.selectionId
          // ignore: cast_nullable_to_non_nullable
          : selectionId as String?,
      promptPayload: promptPayload == const $CopyWithPlaceholder()
          ? _value.promptPayload
          // ignore: cast_nullable_to_non_nullable
          : promptPayload as Map<String, Object?>?,
      blocks: blocks == const $CopyWithPlaceholder()
          ? _value.blocks
          // ignore: cast_nullable_to_non_nullable
          : blocks as List<RunMessageBlock>?,
      text: text == const $CopyWithPlaceholder()
          ? _value.text
          // ignore: cast_nullable_to_non_nullable
          : text as String?,
      selection: selection == const $CopyWithPlaceholder()
          ? _value.selection
          // ignore: cast_nullable_to_non_nullable
          : selection as ModelSelection?,
      origin: origin == const $CopyWithPlaceholder()
          ? _value.origin
          // ignore: cast_nullable_to_non_nullable
          : origin as CreateConversationRunRequestOriginEnum?,
      parentRun: parentRun == const $CopyWithPlaceholder()
          ? _value.parentRun
          // ignore: cast_nullable_to_non_nullable
          : parentRun as String?,
      hints: hints == const $CopyWithPlaceholder()
          ? _value.hints
          // ignore: cast_nullable_to_non_nullable
          : hints as PromptHints?,
      localCandidates: localCandidates == const $CopyWithPlaceholder()
          ? _value.localCandidates
          // ignore: cast_nullable_to_non_nullable
          : localCandidates as List<SelectionCandidate>?,
    );
  }
}

extension $CreateConversationRunRequestCopyWith
    on CreateConversationRunRequest {
  /// Returns a callable class that can be used as follows: `instanceOfCreateConversationRunRequest.copyWith(...)` or like so:`instanceOfCreateConversationRunRequest.copyWith.fieldName(...)`.
  // ignore: library_private_types_in_public_api
  _$CreateConversationRunRequestCWProxy get copyWith =>
      _$CreateConversationRunRequestCWProxyImpl(this);
}

// **************************************************************************
// JsonSerializableGenerator
// **************************************************************************

CreateConversationRunRequest _$CreateConversationRunRequestFromJson(
  Map<String, dynamic> json,
) => $checkedCreate(
  'CreateConversationRunRequest',
  json,
  ($checkedConvert) {
    final val = CreateConversationRunRequest(
      selectionId: $checkedConvert('selection_id', (v) => v as String?),
      promptPayload: $checkedConvert(
        'prompt_payload',
        (v) => v as Map<String, dynamic>?,
      ),
      blocks: $checkedConvert(
        'blocks',
        (v) => (v as List<dynamic>?)
            ?.map((e) => RunMessageBlock.fromJson(e as Map<String, dynamic>))
            .toList(),
      ),
      text: $checkedConvert('text', (v) => v as String?),
      selection: $checkedConvert(
        'selection',
        (v) => v == null
            ? null
            : ModelSelection.fromJson(v as Map<String, dynamic>),
      ),
      origin: $checkedConvert(
        'origin',
        (v) => $enumDecodeNullable(
          _$CreateConversationRunRequestOriginEnumEnumMap,
          v,
        ),
      ),
      parentRun: $checkedConvert('parent_run', (v) => v as String?),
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
    );
    return val;
  },
  fieldKeyMap: const {
    'selectionId': 'selection_id',
    'promptPayload': 'prompt_payload',
    'parentRun': 'parent_run',
    'localCandidates': 'local_candidates',
  },
);

Map<String, dynamic> _$CreateConversationRunRequestToJson(
  CreateConversationRunRequest instance,
) => <String, dynamic>{
  'selection_id': ?instance.selectionId,
  'prompt_payload': ?instance.promptPayload,
  'blocks': ?instance.blocks?.map((e) => e.toJson()).toList(),
  'text': ?instance.text,
  'selection': ?instance.selection?.toJson(),
  'origin': ?_$CreateConversationRunRequestOriginEnumEnumMap[instance.origin],
  'parent_run': ?instance.parentRun,
  'hints': ?instance.hints?.toJson(),
  'local_candidates': ?instance.localCandidates
      ?.map((e) => e.toJson())
      .toList(),
};

const _$CreateConversationRunRequestOriginEnumEnumMap = {
  CreateConversationRunRequestOriginEnum.person: 'person',
  CreateConversationRunRequestOriginEnum.routine: 'routine',
  CreateConversationRunRequestOriginEnum.outside: 'outside',
};
