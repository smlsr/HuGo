// GENERATED CODE - DO NOT MODIFY BY HAND

part of 'create_assignment_request.dart';

// **************************************************************************
// CopyWithGenerator
// **************************************************************************

abstract class _$CreateAssignmentRequestCWProxy {
  CreateAssignmentRequest requesterBotId(String requesterBotId);

  CreateAssignmentRequest assigneeBotId(String assigneeBotId);

  CreateAssignmentRequest brief(String brief);

  CreateAssignmentRequest mode(CreateAssignmentRequestModeEnum mode);

  CreateAssignmentRequest origin(CreateAssignmentRequestOriginEnum? origin);

  CreateAssignmentRequest parentAssignmentId(String? parentAssignmentId);

  CreateAssignmentRequest rootId(String? rootId);

  CreateAssignmentRequest rootRunId(String? rootRunId);

  CreateAssignmentRequest conversationId(String? conversationId);

  CreateAssignmentRequest requesterRunId(String? requesterRunId);

  CreateAssignmentRequest startingApprovalMode(
    CreateAssignmentRequestStartingApprovalModeEnum? startingApprovalMode,
  );

  CreateAssignmentRequest payload(Map<String, Object?>? payload);

  CreateAssignmentRequest artifactRefs(List<ArtifactRef>? artifactRefs);

  CreateAssignmentRequest deadline(DateTime? deadline);

  /// This function **does support** nullification of nullable fields. All `null` values passed to `non-nullable` fields will be ignored. You can also use `CreateAssignmentRequest(...).copyWith.fieldName(...)` to override fields one at a time with nullification support.
  ///
  /// Usage
  /// ```dart
  /// CreateAssignmentRequest(...).copyWith(id: 12, name: "My name")
  /// ````
  CreateAssignmentRequest call({
    String requesterBotId,
    String assigneeBotId,
    String brief,
    CreateAssignmentRequestModeEnum mode,
    CreateAssignmentRequestOriginEnum? origin,
    String? parentAssignmentId,
    String? rootId,
    String? rootRunId,
    String? conversationId,
    String? requesterRunId,
    CreateAssignmentRequestStartingApprovalModeEnum? startingApprovalMode,
    Map<String, Object?>? payload,
    List<ArtifactRef>? artifactRefs,
    DateTime? deadline,
  });
}

/// Proxy class for `copyWith` functionality. This is a callable class and can be used as follows: `instanceOfCreateAssignmentRequest.copyWith(...)`. Additionally contains functions for specific fields e.g. `instanceOfCreateAssignmentRequest.copyWith.fieldName(...)`
class _$CreateAssignmentRequestCWProxyImpl
    implements _$CreateAssignmentRequestCWProxy {
  const _$CreateAssignmentRequestCWProxyImpl(this._value);

  final CreateAssignmentRequest _value;

  @override
  CreateAssignmentRequest requesterBotId(String requesterBotId) =>
      this(requesterBotId: requesterBotId);

  @override
  CreateAssignmentRequest assigneeBotId(String assigneeBotId) =>
      this(assigneeBotId: assigneeBotId);

  @override
  CreateAssignmentRequest brief(String brief) => this(brief: brief);

  @override
  CreateAssignmentRequest mode(CreateAssignmentRequestModeEnum mode) =>
      this(mode: mode);

  @override
  CreateAssignmentRequest origin(CreateAssignmentRequestOriginEnum? origin) =>
      this(origin: origin);

  @override
  CreateAssignmentRequest parentAssignmentId(String? parentAssignmentId) =>
      this(parentAssignmentId: parentAssignmentId);

  @override
  CreateAssignmentRequest rootId(String? rootId) => this(rootId: rootId);

  @override
  CreateAssignmentRequest rootRunId(String? rootRunId) =>
      this(rootRunId: rootRunId);

  @override
  CreateAssignmentRequest conversationId(String? conversationId) =>
      this(conversationId: conversationId);

  @override
  CreateAssignmentRequest requesterRunId(String? requesterRunId) =>
      this(requesterRunId: requesterRunId);

  @override
  CreateAssignmentRequest startingApprovalMode(
    CreateAssignmentRequestStartingApprovalModeEnum? startingApprovalMode,
  ) => this(startingApprovalMode: startingApprovalMode);

  @override
  CreateAssignmentRequest payload(Map<String, Object?>? payload) =>
      this(payload: payload);

  @override
  CreateAssignmentRequest artifactRefs(List<ArtifactRef>? artifactRefs) =>
      this(artifactRefs: artifactRefs);

  @override
  CreateAssignmentRequest deadline(DateTime? deadline) =>
      this(deadline: deadline);

  @override
  /// This function **does support** nullification of nullable fields. All `null` values passed to `non-nullable` fields will be ignored. You can also use `CreateAssignmentRequest(...).copyWith.fieldName(...)` to override fields one at a time with nullification support.
  ///
  /// Usage
  /// ```dart
  /// CreateAssignmentRequest(...).copyWith(id: 12, name: "My name")
  /// ````
  CreateAssignmentRequest call({
    Object? requesterBotId = const $CopyWithPlaceholder(),
    Object? assigneeBotId = const $CopyWithPlaceholder(),
    Object? brief = const $CopyWithPlaceholder(),
    Object? mode = const $CopyWithPlaceholder(),
    Object? origin = const $CopyWithPlaceholder(),
    Object? parentAssignmentId = const $CopyWithPlaceholder(),
    Object? rootId = const $CopyWithPlaceholder(),
    Object? rootRunId = const $CopyWithPlaceholder(),
    Object? conversationId = const $CopyWithPlaceholder(),
    Object? requesterRunId = const $CopyWithPlaceholder(),
    Object? startingApprovalMode = const $CopyWithPlaceholder(),
    Object? payload = const $CopyWithPlaceholder(),
    Object? artifactRefs = const $CopyWithPlaceholder(),
    Object? deadline = const $CopyWithPlaceholder(),
  }) {
    return CreateAssignmentRequest(
      requesterBotId: requesterBotId == const $CopyWithPlaceholder()
          ? _value.requesterBotId
          // ignore: cast_nullable_to_non_nullable
          : requesterBotId as String,
      assigneeBotId: assigneeBotId == const $CopyWithPlaceholder()
          ? _value.assigneeBotId
          // ignore: cast_nullable_to_non_nullable
          : assigneeBotId as String,
      brief: brief == const $CopyWithPlaceholder()
          ? _value.brief
          // ignore: cast_nullable_to_non_nullable
          : brief as String,
      mode: mode == const $CopyWithPlaceholder()
          ? _value.mode
          // ignore: cast_nullable_to_non_nullable
          : mode as CreateAssignmentRequestModeEnum,
      origin: origin == const $CopyWithPlaceholder()
          ? _value.origin
          // ignore: cast_nullable_to_non_nullable
          : origin as CreateAssignmentRequestOriginEnum?,
      parentAssignmentId: parentAssignmentId == const $CopyWithPlaceholder()
          ? _value.parentAssignmentId
          // ignore: cast_nullable_to_non_nullable
          : parentAssignmentId as String?,
      rootId: rootId == const $CopyWithPlaceholder()
          ? _value.rootId
          // ignore: cast_nullable_to_non_nullable
          : rootId as String?,
      rootRunId: rootRunId == const $CopyWithPlaceholder()
          ? _value.rootRunId
          // ignore: cast_nullable_to_non_nullable
          : rootRunId as String?,
      conversationId: conversationId == const $CopyWithPlaceholder()
          ? _value.conversationId
          // ignore: cast_nullable_to_non_nullable
          : conversationId as String?,
      requesterRunId: requesterRunId == const $CopyWithPlaceholder()
          ? _value.requesterRunId
          // ignore: cast_nullable_to_non_nullable
          : requesterRunId as String?,
      startingApprovalMode: startingApprovalMode == const $CopyWithPlaceholder()
          ? _value.startingApprovalMode
          // ignore: cast_nullable_to_non_nullable
          : startingApprovalMode
                as CreateAssignmentRequestStartingApprovalModeEnum?,
      payload: payload == const $CopyWithPlaceholder()
          ? _value.payload
          // ignore: cast_nullable_to_non_nullable
          : payload as Map<String, Object?>?,
      artifactRefs: artifactRefs == const $CopyWithPlaceholder()
          ? _value.artifactRefs
          // ignore: cast_nullable_to_non_nullable
          : artifactRefs as List<ArtifactRef>?,
      deadline: deadline == const $CopyWithPlaceholder()
          ? _value.deadline
          // ignore: cast_nullable_to_non_nullable
          : deadline as DateTime?,
    );
  }
}

extension $CreateAssignmentRequestCopyWith on CreateAssignmentRequest {
  /// Returns a callable class that can be used as follows: `instanceOfCreateAssignmentRequest.copyWith(...)` or like so:`instanceOfCreateAssignmentRequest.copyWith.fieldName(...)`.
  // ignore: library_private_types_in_public_api
  _$CreateAssignmentRequestCWProxy get copyWith =>
      _$CreateAssignmentRequestCWProxyImpl(this);
}

// **************************************************************************
// JsonSerializableGenerator
// **************************************************************************

CreateAssignmentRequest _$CreateAssignmentRequestFromJson(
  Map<String, dynamic> json,
) => $checkedCreate(
  'CreateAssignmentRequest',
  json,
  ($checkedConvert) {
    $checkKeys(
      json,
      requiredKeys: const [
        'requester_bot_id',
        'assignee_bot_id',
        'brief',
        'mode',
      ],
    );
    final val = CreateAssignmentRequest(
      requesterBotId: $checkedConvert('requester_bot_id', (v) => v as String),
      assigneeBotId: $checkedConvert('assignee_bot_id', (v) => v as String),
      brief: $checkedConvert('brief', (v) => v as String),
      mode: $checkedConvert(
        'mode',
        (v) => $enumDecode(_$CreateAssignmentRequestModeEnumEnumMap, v),
      ),
      origin: $checkedConvert(
        'origin',
        (v) =>
            $enumDecodeNullable(_$CreateAssignmentRequestOriginEnumEnumMap, v),
      ),
      parentAssignmentId: $checkedConvert(
        'parent_assignment_id',
        (v) => v as String?,
      ),
      rootId: $checkedConvert('root_id', (v) => v as String?),
      rootRunId: $checkedConvert('root_run_id', (v) => v as String?),
      conversationId: $checkedConvert('conversation_id', (v) => v as String?),
      requesterRunId: $checkedConvert('requester_run_id', (v) => v as String?),
      startingApprovalMode: $checkedConvert(
        'starting_approval_mode',
        (v) => $enumDecodeNullable(
          _$CreateAssignmentRequestStartingApprovalModeEnumEnumMap,
          v,
        ),
      ),
      payload: $checkedConvert('payload', (v) => v as Map<String, dynamic>?),
      artifactRefs: $checkedConvert(
        'artifact_refs',
        (v) => (v as List<dynamic>?)
            ?.map((e) => ArtifactRef.fromJson(e as Map<String, dynamic>))
            .toList(),
      ),
      deadline: $checkedConvert(
        'deadline',
        (v) => v == null ? null : DateTime.parse(v as String),
      ),
    );
    return val;
  },
  fieldKeyMap: const {
    'requesterBotId': 'requester_bot_id',
    'assigneeBotId': 'assignee_bot_id',
    'parentAssignmentId': 'parent_assignment_id',
    'rootId': 'root_id',
    'rootRunId': 'root_run_id',
    'conversationId': 'conversation_id',
    'requesterRunId': 'requester_run_id',
    'startingApprovalMode': 'starting_approval_mode',
    'artifactRefs': 'artifact_refs',
  },
);

Map<String, dynamic> _$CreateAssignmentRequestToJson(
  CreateAssignmentRequest instance,
) => <String, dynamic>{
  'requester_bot_id': instance.requesterBotId,
  'assignee_bot_id': instance.assigneeBotId,
  'brief': instance.brief,
  'mode': _$CreateAssignmentRequestModeEnumEnumMap[instance.mode]!,
  'origin': ?_$CreateAssignmentRequestOriginEnumEnumMap[instance.origin],
  'parent_assignment_id': ?instance.parentAssignmentId,
  'root_id': ?instance.rootId,
  'root_run_id': ?instance.rootRunId,
  'conversation_id': ?instance.conversationId,
  'requester_run_id': ?instance.requesterRunId,
  'starting_approval_mode':
      ?_$CreateAssignmentRequestStartingApprovalModeEnumEnumMap[instance
          .startingApprovalMode],
  'payload': ?instance.payload,
  'artifact_refs': ?instance.artifactRefs?.map((e) => e.toJson()).toList(),
  'deadline': ?instance.deadline?.toIso8601String(),
};

const _$CreateAssignmentRequestModeEnumEnumMap = {
  CreateAssignmentRequestModeEnum.work: 'work',
  CreateAssignmentRequestModeEnum.consult: 'consult',
  CreateAssignmentRequestModeEnum.notify: 'notify',
};

const _$CreateAssignmentRequestOriginEnumEnumMap = {
  CreateAssignmentRequestOriginEnum.person: 'person',
  CreateAssignmentRequestOriginEnum.routine: 'routine',
  CreateAssignmentRequestOriginEnum.outside: 'outside',
};

const _$CreateAssignmentRequestStartingApprovalModeEnumEnumMap = {
  CreateAssignmentRequestStartingApprovalModeEnum.ask: 'ask',
  CreateAssignmentRequestStartingApprovalModeEnum.auto: 'auto',
  CreateAssignmentRequestStartingApprovalModeEnum.full: 'full',
};
