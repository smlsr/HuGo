// GENERATED CODE - DO NOT MODIFY BY HAND

part of 'approval.dart';

// **************************************************************************
// CopyWithGenerator
// **************************************************************************

abstract class _$ApprovalCWProxy {
  Approval id(String? id);

  Approval runId(String? runId);

  Approval toolCallId(String? toolCallId);

  Approval kind(String? kind);

  Approval summary(String? summary);

  Approval detail(Object? detail);

  Approval status(String? status);

  Approval answer(String? answer);

  Approval answeredBy(String? answeredBy);

  Approval answeredAt(DateTime? answeredAt);

  Approval createdAt(DateTime? createdAt);

  /// This function **does support** nullification of nullable fields. All `null` values passed to `non-nullable` fields will be ignored. You can also use `Approval(...).copyWith.fieldName(...)` to override fields one at a time with nullification support.
  ///
  /// Usage
  /// ```dart
  /// Approval(...).copyWith(id: 12, name: "My name")
  /// ````
  Approval call({
    String? id,
    String? runId,
    String? toolCallId,
    String? kind,
    String? summary,
    Object? detail,
    String? status,
    String? answer,
    String? answeredBy,
    DateTime? answeredAt,
    DateTime? createdAt,
  });
}

/// Proxy class for `copyWith` functionality. This is a callable class and can be used as follows: `instanceOfApproval.copyWith(...)`. Additionally contains functions for specific fields e.g. `instanceOfApproval.copyWith.fieldName(...)`
class _$ApprovalCWProxyImpl implements _$ApprovalCWProxy {
  const _$ApprovalCWProxyImpl(this._value);

  final Approval _value;

  @override
  Approval id(String? id) => this(id: id);

  @override
  Approval runId(String? runId) => this(runId: runId);

  @override
  Approval toolCallId(String? toolCallId) => this(toolCallId: toolCallId);

  @override
  Approval kind(String? kind) => this(kind: kind);

  @override
  Approval summary(String? summary) => this(summary: summary);

  @override
  Approval detail(Object? detail) => this(detail: detail);

  @override
  Approval status(String? status) => this(status: status);

  @override
  Approval answer(String? answer) => this(answer: answer);

  @override
  Approval answeredBy(String? answeredBy) => this(answeredBy: answeredBy);

  @override
  Approval answeredAt(DateTime? answeredAt) => this(answeredAt: answeredAt);

  @override
  Approval createdAt(DateTime? createdAt) => this(createdAt: createdAt);

  @override
  /// This function **does support** nullification of nullable fields. All `null` values passed to `non-nullable` fields will be ignored. You can also use `Approval(...).copyWith.fieldName(...)` to override fields one at a time with nullification support.
  ///
  /// Usage
  /// ```dart
  /// Approval(...).copyWith(id: 12, name: "My name")
  /// ````
  Approval call({
    Object? id = const $CopyWithPlaceholder(),
    Object? runId = const $CopyWithPlaceholder(),
    Object? toolCallId = const $CopyWithPlaceholder(),
    Object? kind = const $CopyWithPlaceholder(),
    Object? summary = const $CopyWithPlaceholder(),
    Object? detail = const $CopyWithPlaceholder(),
    Object? status = const $CopyWithPlaceholder(),
    Object? answer = const $CopyWithPlaceholder(),
    Object? answeredBy = const $CopyWithPlaceholder(),
    Object? answeredAt = const $CopyWithPlaceholder(),
    Object? createdAt = const $CopyWithPlaceholder(),
  }) {
    return Approval(
      id: id == const $CopyWithPlaceholder()
          ? _value.id
          // ignore: cast_nullable_to_non_nullable
          : id as String?,
      runId: runId == const $CopyWithPlaceholder()
          ? _value.runId
          // ignore: cast_nullable_to_non_nullable
          : runId as String?,
      toolCallId: toolCallId == const $CopyWithPlaceholder()
          ? _value.toolCallId
          // ignore: cast_nullable_to_non_nullable
          : toolCallId as String?,
      kind: kind == const $CopyWithPlaceholder()
          ? _value.kind
          // ignore: cast_nullable_to_non_nullable
          : kind as String?,
      summary: summary == const $CopyWithPlaceholder()
          ? _value.summary
          // ignore: cast_nullable_to_non_nullable
          : summary as String?,
      detail: detail == const $CopyWithPlaceholder()
          ? _value.detail
          // ignore: cast_nullable_to_non_nullable
          : detail as Object?,
      status: status == const $CopyWithPlaceholder()
          ? _value.status
          // ignore: cast_nullable_to_non_nullable
          : status as String?,
      answer: answer == const $CopyWithPlaceholder()
          ? _value.answer
          // ignore: cast_nullable_to_non_nullable
          : answer as String?,
      answeredBy: answeredBy == const $CopyWithPlaceholder()
          ? _value.answeredBy
          // ignore: cast_nullable_to_non_nullable
          : answeredBy as String?,
      answeredAt: answeredAt == const $CopyWithPlaceholder()
          ? _value.answeredAt
          // ignore: cast_nullable_to_non_nullable
          : answeredAt as DateTime?,
      createdAt: createdAt == const $CopyWithPlaceholder()
          ? _value.createdAt
          // ignore: cast_nullable_to_non_nullable
          : createdAt as DateTime?,
    );
  }
}

extension $ApprovalCopyWith on Approval {
  /// Returns a callable class that can be used as follows: `instanceOfApproval.copyWith(...)` or like so:`instanceOfApproval.copyWith.fieldName(...)`.
  // ignore: library_private_types_in_public_api
  _$ApprovalCWProxy get copyWith => _$ApprovalCWProxyImpl(this);
}

// **************************************************************************
// JsonSerializableGenerator
// **************************************************************************

Approval _$ApprovalFromJson(Map<String, dynamic> json) => $checkedCreate(
  'Approval',
  json,
  ($checkedConvert) {
    final val = Approval(
      id: $checkedConvert('id', (v) => v as String?),
      runId: $checkedConvert('run_id', (v) => v as String?),
      toolCallId: $checkedConvert('tool_call_id', (v) => v as String?),
      kind: $checkedConvert('kind', (v) => v as String?),
      summary: $checkedConvert('summary', (v) => v as String?),
      detail: $checkedConvert('detail', (v) => v),
      status: $checkedConvert('status', (v) => v as String?),
      answer: $checkedConvert('answer', (v) => v as String?),
      answeredBy: $checkedConvert('answered_by', (v) => v as String?),
      answeredAt: $checkedConvert(
        'answered_at',
        (v) => v == null ? null : DateTime.parse(v as String),
      ),
      createdAt: $checkedConvert(
        'created_at',
        (v) => v == null ? null : DateTime.parse(v as String),
      ),
    );
    return val;
  },
  fieldKeyMap: const {
    'runId': 'run_id',
    'toolCallId': 'tool_call_id',
    'answeredBy': 'answered_by',
    'answeredAt': 'answered_at',
    'createdAt': 'created_at',
  },
);

Map<String, dynamic> _$ApprovalToJson(Approval instance) => <String, dynamic>{
  'id': ?instance.id,
  'run_id': ?instance.runId,
  'tool_call_id': ?instance.toolCallId,
  'kind': ?instance.kind,
  'summary': ?instance.summary,
  'detail': ?instance.detail,
  'status': ?instance.status,
  'answer': ?instance.answer,
  'answered_by': ?instance.answeredBy,
  'answered_at': ?instance.answeredAt?.toIso8601String(),
  'created_at': ?instance.createdAt?.toIso8601String(),
};
