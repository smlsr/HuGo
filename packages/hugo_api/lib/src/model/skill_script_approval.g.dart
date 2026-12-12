// GENERATED CODE - DO NOT MODIFY BY HAND

part of 'skill_script_approval.dart';

// **************************************************************************
// CopyWithGenerator
// **************************************************************************

abstract class _$SkillScriptApprovalCWProxy {
  SkillScriptApproval id(String? id);

  SkillScriptApproval skillId(String? skillId);

  SkillScriptApproval scriptPath(String? scriptPath);

  SkillScriptApproval scriptSha256(String? scriptSha256);

  SkillScriptApproval runtime(SkillScriptApprovalRuntimeEnum? runtime);

  SkillScriptApproval approvedBy(String? approvedBy);

  SkillScriptApproval approvedAt(DateTime? approvedAt);

  SkillScriptApproval revokedAt(DateTime? revokedAt);

  /// This function **does support** nullification of nullable fields. All `null` values passed to `non-nullable` fields will be ignored. You can also use `SkillScriptApproval(...).copyWith.fieldName(...)` to override fields one at a time with nullification support.
  ///
  /// Usage
  /// ```dart
  /// SkillScriptApproval(...).copyWith(id: 12, name: "My name")
  /// ````
  SkillScriptApproval call({
    String? id,
    String? skillId,
    String? scriptPath,
    String? scriptSha256,
    SkillScriptApprovalRuntimeEnum? runtime,
    String? approvedBy,
    DateTime? approvedAt,
    DateTime? revokedAt,
  });
}

/// Proxy class for `copyWith` functionality. This is a callable class and can be used as follows: `instanceOfSkillScriptApproval.copyWith(...)`. Additionally contains functions for specific fields e.g. `instanceOfSkillScriptApproval.copyWith.fieldName(...)`
class _$SkillScriptApprovalCWProxyImpl implements _$SkillScriptApprovalCWProxy {
  const _$SkillScriptApprovalCWProxyImpl(this._value);

  final SkillScriptApproval _value;

  @override
  SkillScriptApproval id(String? id) => this(id: id);

  @override
  SkillScriptApproval skillId(String? skillId) => this(skillId: skillId);

  @override
  SkillScriptApproval scriptPath(String? scriptPath) =>
      this(scriptPath: scriptPath);

  @override
  SkillScriptApproval scriptSha256(String? scriptSha256) =>
      this(scriptSha256: scriptSha256);

  @override
  SkillScriptApproval runtime(SkillScriptApprovalRuntimeEnum? runtime) =>
      this(runtime: runtime);

  @override
  SkillScriptApproval approvedBy(String? approvedBy) =>
      this(approvedBy: approvedBy);

  @override
  SkillScriptApproval approvedAt(DateTime? approvedAt) =>
      this(approvedAt: approvedAt);

  @override
  SkillScriptApproval revokedAt(DateTime? revokedAt) =>
      this(revokedAt: revokedAt);

  @override
  /// This function **does support** nullification of nullable fields. All `null` values passed to `non-nullable` fields will be ignored. You can also use `SkillScriptApproval(...).copyWith.fieldName(...)` to override fields one at a time with nullification support.
  ///
  /// Usage
  /// ```dart
  /// SkillScriptApproval(...).copyWith(id: 12, name: "My name")
  /// ````
  SkillScriptApproval call({
    Object? id = const $CopyWithPlaceholder(),
    Object? skillId = const $CopyWithPlaceholder(),
    Object? scriptPath = const $CopyWithPlaceholder(),
    Object? scriptSha256 = const $CopyWithPlaceholder(),
    Object? runtime = const $CopyWithPlaceholder(),
    Object? approvedBy = const $CopyWithPlaceholder(),
    Object? approvedAt = const $CopyWithPlaceholder(),
    Object? revokedAt = const $CopyWithPlaceholder(),
  }) {
    return SkillScriptApproval(
      id: id == const $CopyWithPlaceholder()
          ? _value.id
          // ignore: cast_nullable_to_non_nullable
          : id as String?,
      skillId: skillId == const $CopyWithPlaceholder()
          ? _value.skillId
          // ignore: cast_nullable_to_non_nullable
          : skillId as String?,
      scriptPath: scriptPath == const $CopyWithPlaceholder()
          ? _value.scriptPath
          // ignore: cast_nullable_to_non_nullable
          : scriptPath as String?,
      scriptSha256: scriptSha256 == const $CopyWithPlaceholder()
          ? _value.scriptSha256
          // ignore: cast_nullable_to_non_nullable
          : scriptSha256 as String?,
      runtime: runtime == const $CopyWithPlaceholder()
          ? _value.runtime
          // ignore: cast_nullable_to_non_nullable
          : runtime as SkillScriptApprovalRuntimeEnum?,
      approvedBy: approvedBy == const $CopyWithPlaceholder()
          ? _value.approvedBy
          // ignore: cast_nullable_to_non_nullable
          : approvedBy as String?,
      approvedAt: approvedAt == const $CopyWithPlaceholder()
          ? _value.approvedAt
          // ignore: cast_nullable_to_non_nullable
          : approvedAt as DateTime?,
      revokedAt: revokedAt == const $CopyWithPlaceholder()
          ? _value.revokedAt
          // ignore: cast_nullable_to_non_nullable
          : revokedAt as DateTime?,
    );
  }
}

extension $SkillScriptApprovalCopyWith on SkillScriptApproval {
  /// Returns a callable class that can be used as follows: `instanceOfSkillScriptApproval.copyWith(...)` or like so:`instanceOfSkillScriptApproval.copyWith.fieldName(...)`.
  // ignore: library_private_types_in_public_api
  _$SkillScriptApprovalCWProxy get copyWith =>
      _$SkillScriptApprovalCWProxyImpl(this);
}

// **************************************************************************
// JsonSerializableGenerator
// **************************************************************************

SkillScriptApproval _$SkillScriptApprovalFromJson(Map<String, dynamic> json) =>
    $checkedCreate(
      'SkillScriptApproval',
      json,
      ($checkedConvert) {
        final val = SkillScriptApproval(
          id: $checkedConvert('id', (v) => v as String?),
          skillId: $checkedConvert('skill_id', (v) => v as String?),
          scriptPath: $checkedConvert('script_path', (v) => v as String?),
          scriptSha256: $checkedConvert('script_sha256', (v) => v as String?),
          runtime: $checkedConvert(
            'runtime',
            (v) =>
                $enumDecodeNullable(_$SkillScriptApprovalRuntimeEnumEnumMap, v),
          ),
          approvedBy: $checkedConvert('approved_by', (v) => v as String?),
          approvedAt: $checkedConvert(
            'approved_at',
            (v) => v == null ? null : DateTime.parse(v as String),
          ),
          revokedAt: $checkedConvert(
            'revoked_at',
            (v) => v == null ? null : DateTime.parse(v as String),
          ),
        );
        return val;
      },
      fieldKeyMap: const {
        'skillId': 'skill_id',
        'scriptPath': 'script_path',
        'scriptSha256': 'script_sha256',
        'approvedBy': 'approved_by',
        'approvedAt': 'approved_at',
        'revokedAt': 'revoked_at',
      },
    );

Map<String, dynamic> _$SkillScriptApprovalToJson(
  SkillScriptApproval instance,
) => <String, dynamic>{
  'id': ?instance.id,
  'skill_id': ?instance.skillId,
  'script_path': ?instance.scriptPath,
  'script_sha256': ?instance.scriptSha256,
  'runtime': ?_$SkillScriptApprovalRuntimeEnumEnumMap[instance.runtime],
  'approved_by': ?instance.approvedBy,
  'approved_at': ?instance.approvedAt?.toIso8601String(),
  'revoked_at': ?instance.revokedAt?.toIso8601String(),
};

const _$SkillScriptApprovalRuntimeEnumEnumMap = {
  SkillScriptApprovalRuntimeEnum.python3: 'python3',
  SkillScriptApprovalRuntimeEnum.bash: 'bash',
};
