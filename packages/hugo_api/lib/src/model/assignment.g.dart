// GENERATED CODE - DO NOT MODIFY BY HAND

part of 'assignment.dart';

// **************************************************************************
// CopyWithGenerator
// **************************************************************************

abstract class _$AssignmentCWProxy {
  Assignment id(String id);

  Assignment rootId(String rootId);

  Assignment parentId(String? parentId);

  Assignment rootRunId(String? rootRunId);

  Assignment depth(int depth);

  Assignment origin(AssignmentOriginEnum origin);

  Assignment policyMode(AssignmentPolicyModeEnum? policyMode);

  Assignment tainted(bool? tainted);

  Assignment requester(AssignmentParty requester);

  Assignment assignee(AssignmentParty assignee);

  Assignment brief(String brief);

  Assignment mode(AssignmentModeEnum mode);

  Assignment status(AssignmentStatusEnum status);

  Assignment payload(Map<String, Object?>? payload);

  Assignment artifactRefs(List<ArtifactRef>? artifactRefs);

  Assignment result(String? result);

  Assignment resultData(Map<String, Object?>? resultData);

  Assignment resultArtifacts(List<ArtifactRef>? resultArtifacts);

  Assignment delegatedByUserId(String? delegatedByUserId);

  Assignment routedDeviceId(String? routedDeviceId);

  Assignment routedCommandId(String? routedCommandId);

  Assignment deadline(DateTime? deadline);

  /// This function **does support** nullification of nullable fields. All `null` values passed to `non-nullable` fields will be ignored. You can also use `Assignment(...).copyWith.fieldName(...)` to override fields one at a time with nullification support.
  ///
  /// Usage
  /// ```dart
  /// Assignment(...).copyWith(id: 12, name: "My name")
  /// ````
  Assignment call({
    String id,
    String rootId,
    String? parentId,
    String? rootRunId,
    int depth,
    AssignmentOriginEnum origin,
    AssignmentPolicyModeEnum? policyMode,
    bool? tainted,
    AssignmentParty requester,
    AssignmentParty assignee,
    String brief,
    AssignmentModeEnum mode,
    AssignmentStatusEnum status,
    Map<String, Object?>? payload,
    List<ArtifactRef>? artifactRefs,
    String? result,
    Map<String, Object?>? resultData,
    List<ArtifactRef>? resultArtifacts,
    String? delegatedByUserId,
    String? routedDeviceId,
    String? routedCommandId,
    DateTime? deadline,
  });
}

/// Proxy class for `copyWith` functionality. This is a callable class and can be used as follows: `instanceOfAssignment.copyWith(...)`. Additionally contains functions for specific fields e.g. `instanceOfAssignment.copyWith.fieldName(...)`
class _$AssignmentCWProxyImpl implements _$AssignmentCWProxy {
  const _$AssignmentCWProxyImpl(this._value);

  final Assignment _value;

  @override
  Assignment id(String id) => this(id: id);

  @override
  Assignment rootId(String rootId) => this(rootId: rootId);

  @override
  Assignment parentId(String? parentId) => this(parentId: parentId);

  @override
  Assignment rootRunId(String? rootRunId) => this(rootRunId: rootRunId);

  @override
  Assignment depth(int depth) => this(depth: depth);

  @override
  Assignment origin(AssignmentOriginEnum origin) => this(origin: origin);

  @override
  Assignment policyMode(AssignmentPolicyModeEnum? policyMode) =>
      this(policyMode: policyMode);

  @override
  Assignment tainted(bool? tainted) => this(tainted: tainted);

  @override
  Assignment requester(AssignmentParty requester) => this(requester: requester);

  @override
  Assignment assignee(AssignmentParty assignee) => this(assignee: assignee);

  @override
  Assignment brief(String brief) => this(brief: brief);

  @override
  Assignment mode(AssignmentModeEnum mode) => this(mode: mode);

  @override
  Assignment status(AssignmentStatusEnum status) => this(status: status);

  @override
  Assignment payload(Map<String, Object?>? payload) => this(payload: payload);

  @override
  Assignment artifactRefs(List<ArtifactRef>? artifactRefs) =>
      this(artifactRefs: artifactRefs);

  @override
  Assignment result(String? result) => this(result: result);

  @override
  Assignment resultData(Map<String, Object?>? resultData) =>
      this(resultData: resultData);

  @override
  Assignment resultArtifacts(List<ArtifactRef>? resultArtifacts) =>
      this(resultArtifacts: resultArtifacts);

  @override
  Assignment delegatedByUserId(String? delegatedByUserId) =>
      this(delegatedByUserId: delegatedByUserId);

  @override
  Assignment routedDeviceId(String? routedDeviceId) =>
      this(routedDeviceId: routedDeviceId);

  @override
  Assignment routedCommandId(String? routedCommandId) =>
      this(routedCommandId: routedCommandId);

  @override
  Assignment deadline(DateTime? deadline) => this(deadline: deadline);

  @override
  /// This function **does support** nullification of nullable fields. All `null` values passed to `non-nullable` fields will be ignored. You can also use `Assignment(...).copyWith.fieldName(...)` to override fields one at a time with nullification support.
  ///
  /// Usage
  /// ```dart
  /// Assignment(...).copyWith(id: 12, name: "My name")
  /// ````
  Assignment call({
    Object? id = const $CopyWithPlaceholder(),
    Object? rootId = const $CopyWithPlaceholder(),
    Object? parentId = const $CopyWithPlaceholder(),
    Object? rootRunId = const $CopyWithPlaceholder(),
    Object? depth = const $CopyWithPlaceholder(),
    Object? origin = const $CopyWithPlaceholder(),
    Object? policyMode = const $CopyWithPlaceholder(),
    Object? tainted = const $CopyWithPlaceholder(),
    Object? requester = const $CopyWithPlaceholder(),
    Object? assignee = const $CopyWithPlaceholder(),
    Object? brief = const $CopyWithPlaceholder(),
    Object? mode = const $CopyWithPlaceholder(),
    Object? status = const $CopyWithPlaceholder(),
    Object? payload = const $CopyWithPlaceholder(),
    Object? artifactRefs = const $CopyWithPlaceholder(),
    Object? result = const $CopyWithPlaceholder(),
    Object? resultData = const $CopyWithPlaceholder(),
    Object? resultArtifacts = const $CopyWithPlaceholder(),
    Object? delegatedByUserId = const $CopyWithPlaceholder(),
    Object? routedDeviceId = const $CopyWithPlaceholder(),
    Object? routedCommandId = const $CopyWithPlaceholder(),
    Object? deadline = const $CopyWithPlaceholder(),
  }) {
    return Assignment(
      id: id == const $CopyWithPlaceholder()
          ? _value.id
          // ignore: cast_nullable_to_non_nullable
          : id as String,
      rootId: rootId == const $CopyWithPlaceholder()
          ? _value.rootId
          // ignore: cast_nullable_to_non_nullable
          : rootId as String,
      parentId: parentId == const $CopyWithPlaceholder()
          ? _value.parentId
          // ignore: cast_nullable_to_non_nullable
          : parentId as String?,
      rootRunId: rootRunId == const $CopyWithPlaceholder()
          ? _value.rootRunId
          // ignore: cast_nullable_to_non_nullable
          : rootRunId as String?,
      depth: depth == const $CopyWithPlaceholder()
          ? _value.depth
          // ignore: cast_nullable_to_non_nullable
          : depth as int,
      origin: origin == const $CopyWithPlaceholder()
          ? _value.origin
          // ignore: cast_nullable_to_non_nullable
          : origin as AssignmentOriginEnum,
      policyMode: policyMode == const $CopyWithPlaceholder()
          ? _value.policyMode
          // ignore: cast_nullable_to_non_nullable
          : policyMode as AssignmentPolicyModeEnum?,
      tainted: tainted == const $CopyWithPlaceholder()
          ? _value.tainted
          // ignore: cast_nullable_to_non_nullable
          : tainted as bool?,
      requester: requester == const $CopyWithPlaceholder()
          ? _value.requester
          // ignore: cast_nullable_to_non_nullable
          : requester as AssignmentParty,
      assignee: assignee == const $CopyWithPlaceholder()
          ? _value.assignee
          // ignore: cast_nullable_to_non_nullable
          : assignee as AssignmentParty,
      brief: brief == const $CopyWithPlaceholder()
          ? _value.brief
          // ignore: cast_nullable_to_non_nullable
          : brief as String,
      mode: mode == const $CopyWithPlaceholder()
          ? _value.mode
          // ignore: cast_nullable_to_non_nullable
          : mode as AssignmentModeEnum,
      status: status == const $CopyWithPlaceholder()
          ? _value.status
          // ignore: cast_nullable_to_non_nullable
          : status as AssignmentStatusEnum,
      payload: payload == const $CopyWithPlaceholder()
          ? _value.payload
          // ignore: cast_nullable_to_non_nullable
          : payload as Map<String, Object?>?,
      artifactRefs: artifactRefs == const $CopyWithPlaceholder()
          ? _value.artifactRefs
          // ignore: cast_nullable_to_non_nullable
          : artifactRefs as List<ArtifactRef>?,
      result: result == const $CopyWithPlaceholder()
          ? _value.result
          // ignore: cast_nullable_to_non_nullable
          : result as String?,
      resultData: resultData == const $CopyWithPlaceholder()
          ? _value.resultData
          // ignore: cast_nullable_to_non_nullable
          : resultData as Map<String, Object?>?,
      resultArtifacts: resultArtifacts == const $CopyWithPlaceholder()
          ? _value.resultArtifacts
          // ignore: cast_nullable_to_non_nullable
          : resultArtifacts as List<ArtifactRef>?,
      delegatedByUserId: delegatedByUserId == const $CopyWithPlaceholder()
          ? _value.delegatedByUserId
          // ignore: cast_nullable_to_non_nullable
          : delegatedByUserId as String?,
      routedDeviceId: routedDeviceId == const $CopyWithPlaceholder()
          ? _value.routedDeviceId
          // ignore: cast_nullable_to_non_nullable
          : routedDeviceId as String?,
      routedCommandId: routedCommandId == const $CopyWithPlaceholder()
          ? _value.routedCommandId
          // ignore: cast_nullable_to_non_nullable
          : routedCommandId as String?,
      deadline: deadline == const $CopyWithPlaceholder()
          ? _value.deadline
          // ignore: cast_nullable_to_non_nullable
          : deadline as DateTime?,
    );
  }
}

extension $AssignmentCopyWith on Assignment {
  /// Returns a callable class that can be used as follows: `instanceOfAssignment.copyWith(...)` or like so:`instanceOfAssignment.copyWith.fieldName(...)`.
  // ignore: library_private_types_in_public_api
  _$AssignmentCWProxy get copyWith => _$AssignmentCWProxyImpl(this);
}

// **************************************************************************
// JsonSerializableGenerator
// **************************************************************************

Assignment _$AssignmentFromJson(Map<String, dynamic> json) => $checkedCreate(
  'Assignment',
  json,
  ($checkedConvert) {
    $checkKeys(
      json,
      requiredKeys: const [
        'id',
        'root_id',
        'depth',
        'origin',
        'requester',
        'assignee',
        'brief',
        'mode',
        'status',
      ],
    );
    final val = Assignment(
      id: $checkedConvert('id', (v) => v as String),
      rootId: $checkedConvert('root_id', (v) => v as String),
      parentId: $checkedConvert('parent_id', (v) => v as String?),
      rootRunId: $checkedConvert('root_run_id', (v) => v as String?),
      depth: $checkedConvert('depth', (v) => (v as num).toInt()),
      origin: $checkedConvert(
        'origin',
        (v) => $enumDecode(_$AssignmentOriginEnumEnumMap, v),
      ),
      policyMode: $checkedConvert(
        'policy_mode',
        (v) => $enumDecodeNullable(_$AssignmentPolicyModeEnumEnumMap, v),
      ),
      tainted: $checkedConvert('tainted', (v) => v as bool?),
      requester: $checkedConvert(
        'requester',
        (v) => AssignmentParty.fromJson(v as Map<String, dynamic>),
      ),
      assignee: $checkedConvert(
        'assignee',
        (v) => AssignmentParty.fromJson(v as Map<String, dynamic>),
      ),
      brief: $checkedConvert('brief', (v) => v as String),
      mode: $checkedConvert(
        'mode',
        (v) => $enumDecode(_$AssignmentModeEnumEnumMap, v),
      ),
      status: $checkedConvert(
        'status',
        (v) => $enumDecode(_$AssignmentStatusEnumEnumMap, v),
      ),
      payload: $checkedConvert('payload', (v) => v as Map<String, dynamic>?),
      artifactRefs: $checkedConvert(
        'artifact_refs',
        (v) => (v as List<dynamic>?)
            ?.map((e) => ArtifactRef.fromJson(e as Map<String, dynamic>))
            .toList(),
      ),
      result: $checkedConvert('result', (v) => v as String?),
      resultData: $checkedConvert(
        'result_data',
        (v) => v as Map<String, dynamic>?,
      ),
      resultArtifacts: $checkedConvert(
        'result_artifacts',
        (v) => (v as List<dynamic>?)
            ?.map((e) => ArtifactRef.fromJson(e as Map<String, dynamic>))
            .toList(),
      ),
      delegatedByUserId: $checkedConvert(
        'delegated_by_user_id',
        (v) => v as String?,
      ),
      routedDeviceId: $checkedConvert('routed_device_id', (v) => v as String?),
      routedCommandId: $checkedConvert(
        'routed_command_id',
        (v) => v as String?,
      ),
      deadline: $checkedConvert(
        'deadline',
        (v) => v == null ? null : DateTime.parse(v as String),
      ),
    );
    return val;
  },
  fieldKeyMap: const {
    'rootId': 'root_id',
    'parentId': 'parent_id',
    'rootRunId': 'root_run_id',
    'policyMode': 'policy_mode',
    'artifactRefs': 'artifact_refs',
    'resultData': 'result_data',
    'resultArtifacts': 'result_artifacts',
    'delegatedByUserId': 'delegated_by_user_id',
    'routedDeviceId': 'routed_device_id',
    'routedCommandId': 'routed_command_id',
  },
);

Map<String, dynamic> _$AssignmentToJson(Assignment instance) =>
    <String, dynamic>{
      'id': instance.id,
      'root_id': instance.rootId,
      'parent_id': ?instance.parentId,
      'root_run_id': ?instance.rootRunId,
      'depth': instance.depth,
      'origin': _$AssignmentOriginEnumEnumMap[instance.origin]!,
      'policy_mode': ?_$AssignmentPolicyModeEnumEnumMap[instance.policyMode],
      'tainted': ?instance.tainted,
      'requester': instance.requester.toJson(),
      'assignee': instance.assignee.toJson(),
      'brief': instance.brief,
      'mode': _$AssignmentModeEnumEnumMap[instance.mode]!,
      'status': _$AssignmentStatusEnumEnumMap[instance.status]!,
      'payload': ?instance.payload,
      'artifact_refs': ?instance.artifactRefs?.map((e) => e.toJson()).toList(),
      'result': ?instance.result,
      'result_data': ?instance.resultData,
      'result_artifacts': ?instance.resultArtifacts
          ?.map((e) => e.toJson())
          .toList(),
      'delegated_by_user_id': ?instance.delegatedByUserId,
      'routed_device_id': ?instance.routedDeviceId,
      'routed_command_id': ?instance.routedCommandId,
      'deadline': ?instance.deadline?.toIso8601String(),
    };

const _$AssignmentOriginEnumEnumMap = {
  AssignmentOriginEnum.person: 'person',
  AssignmentOriginEnum.routine: 'routine',
  AssignmentOriginEnum.outside: 'outside',
};

const _$AssignmentPolicyModeEnumEnumMap = {
  AssignmentPolicyModeEnum.ask: 'ask',
  AssignmentPolicyModeEnum.auto: 'auto',
  AssignmentPolicyModeEnum.full: 'full',
};

const _$AssignmentModeEnumEnumMap = {
  AssignmentModeEnum.work: 'work',
  AssignmentModeEnum.consult: 'consult',
  AssignmentModeEnum.notify: 'notify',
};

const _$AssignmentStatusEnumEnumMap = {
  AssignmentStatusEnum.open: 'open',
  AssignmentStatusEnum.working: 'working',
  AssignmentStatusEnum.waiting: 'waiting',
  AssignmentStatusEnum.done: 'done',
  AssignmentStatusEnum.failed: 'failed',
  AssignmentStatusEnum.cancelled: 'cancelled',
};
