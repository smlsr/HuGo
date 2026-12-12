// GENERATED CODE - DO NOT MODIFY BY HAND

part of 'skill_script_approval_summary.dart';

// **************************************************************************
// CopyWithGenerator
// **************************************************************************

abstract class _$SkillScriptApprovalSummaryCWProxy {
  SkillScriptApprovalSummary approved(bool? approved);

  SkillScriptApprovalSummary approvalId(String? approvalId);

  SkillScriptApprovalSummary runtime(String? runtime);

  SkillScriptApprovalSummary approvedBy(String? approvedBy);

  SkillScriptApprovalSummary approvedAt(DateTime? approvedAt);

  /// This function **does support** nullification of nullable fields. All `null` values passed to `non-nullable` fields will be ignored. You can also use `SkillScriptApprovalSummary(...).copyWith.fieldName(...)` to override fields one at a time with nullification support.
  ///
  /// Usage
  /// ```dart
  /// SkillScriptApprovalSummary(...).copyWith(id: 12, name: "My name")
  /// ````
  SkillScriptApprovalSummary call({
    bool? approved,
    String? approvalId,
    String? runtime,
    String? approvedBy,
    DateTime? approvedAt,
  });
}

/// Proxy class for `copyWith` functionality. This is a callable class and can be used as follows: `instanceOfSkillScriptApprovalSummary.copyWith(...)`. Additionally contains functions for specific fields e.g. `instanceOfSkillScriptApprovalSummary.copyWith.fieldName(...)`
class _$SkillScriptApprovalSummaryCWProxyImpl
    implements _$SkillScriptApprovalSummaryCWProxy {
  const _$SkillScriptApprovalSummaryCWProxyImpl(this._value);

  final SkillScriptApprovalSummary _value;

  @override
  SkillScriptApprovalSummary approved(bool? approved) =>
      this(approved: approved);

  @override
  SkillScriptApprovalSummary approvalId(String? approvalId) =>
      this(approvalId: approvalId);

  @override
  SkillScriptApprovalSummary runtime(String? runtime) => this(runtime: runtime);

  @override
  SkillScriptApprovalSummary approvedBy(String? approvedBy) =>
      this(approvedBy: approvedBy);

  @override
  SkillScriptApprovalSummary approvedAt(DateTime? approvedAt) =>
      this(approvedAt: approvedAt);

  @override
  /// This function **does support** nullification of nullable fields. All `null` values passed to `non-nullable` fields will be ignored. You can also use `SkillScriptApprovalSummary(...).copyWith.fieldName(...)` to override fields one at a time with nullification support.
  ///
  /// Usage
  /// ```dart
  /// SkillScriptApprovalSummary(...).copyWith(id: 12, name: "My name")
  /// ````
  SkillScriptApprovalSummary call({
    Object? approved = const $CopyWithPlaceholder(),
    Object? approvalId = const $CopyWithPlaceholder(),
    Object? runtime = const $CopyWithPlaceholder(),
    Object? approvedBy = const $CopyWithPlaceholder(),
    Object? approvedAt = const $CopyWithPlaceholder(),
  }) {
    return SkillScriptApprovalSummary(
      approved: approved == const $CopyWithPlaceholder()
          ? _value.approved
          // ignore: cast_nullable_to_non_nullable
          : approved as bool?,
      approvalId: approvalId == const $CopyWithPlaceholder()
          ? _value.approvalId
          // ignore: cast_nullable_to_non_nullable
          : approvalId as String?,
      runtime: runtime == const $CopyWithPlaceholder()
          ? _value.runtime
          // ignore: cast_nullable_to_non_nullable
          : runtime as String?,
      approvedBy: approvedBy == const $CopyWithPlaceholder()
          ? _value.approvedBy
          // ignore: cast_nullable_to_non_nullable
          : approvedBy as String?,
      approvedAt: approvedAt == const $CopyWithPlaceholder()
          ? _value.approvedAt
          // ignore: cast_nullable_to_non_nullable
          : approvedAt as DateTime?,
    );
  }
}

extension $SkillScriptApprovalSummaryCopyWith on SkillScriptApprovalSummary {
  /// Returns a callable class that can be used as follows: `instanceOfSkillScriptApprovalSummary.copyWith(...)` or like so:`instanceOfSkillScriptApprovalSummary.copyWith.fieldName(...)`.
  // ignore: library_private_types_in_public_api
  _$SkillScriptApprovalSummaryCWProxy get copyWith =>
      _$SkillScriptApprovalSummaryCWProxyImpl(this);
}

// **************************************************************************
// JsonSerializableGenerator
// **************************************************************************

SkillScriptApprovalSummary _$SkillScriptApprovalSummaryFromJson(
  Map<String, dynamic> json,
) => $checkedCreate(
  'SkillScriptApprovalSummary',
  json,
  ($checkedConvert) {
    final val = SkillScriptApprovalSummary(
      approved: $checkedConvert('approved', (v) => v as bool?),
      approvalId: $checkedConvert('approval_id', (v) => v as String?),
      runtime: $checkedConvert('runtime', (v) => v as String?),
      approvedBy: $checkedConvert('approved_by', (v) => v as String?),
      approvedAt: $checkedConvert(
        'approved_at',
        (v) => v == null ? null : DateTime.parse(v as String),
      ),
    );
    return val;
  },
  fieldKeyMap: const {
    'approvalId': 'approval_id',
    'approvedBy': 'approved_by',
    'approvedAt': 'approved_at',
  },
);

Map<String, dynamic> _$SkillScriptApprovalSummaryToJson(
  SkillScriptApprovalSummary instance,
) => <String, dynamic>{
  'approved': ?instance.approved,
  'approval_id': ?instance.approvalId,
  'runtime': ?instance.runtime,
  'approved_by': ?instance.approvedBy,
  'approved_at': ?instance.approvedAt?.toIso8601String(),
};
