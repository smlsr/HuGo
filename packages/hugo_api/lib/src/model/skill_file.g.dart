// GENERATED CODE - DO NOT MODIFY BY HAND

part of 'skill_file.dart';

// **************************************************************************
// CopyWithGenerator
// **************************************************************************

abstract class _$SkillFileCWProxy {
  SkillFile skillId(String? skillId);

  SkillFile revision(int? revision);

  SkillFile path(String? path);

  SkillFile contentType(String? contentType);

  SkillFile sizeBytes(int? sizeBytes);

  SkillFile sha256(String? sha256);

  SkillFile executable(bool? executable);

  SkillFile createdAt(DateTime? createdAt);

  SkillFile approval(SkillScriptApprovalSummary? approval);

  /// This function **does support** nullification of nullable fields. All `null` values passed to `non-nullable` fields will be ignored. You can also use `SkillFile(...).copyWith.fieldName(...)` to override fields one at a time with nullification support.
  ///
  /// Usage
  /// ```dart
  /// SkillFile(...).copyWith(id: 12, name: "My name")
  /// ````
  SkillFile call({
    String? skillId,
    int? revision,
    String? path,
    String? contentType,
    int? sizeBytes,
    String? sha256,
    bool? executable,
    DateTime? createdAt,
    SkillScriptApprovalSummary? approval,
  });
}

/// Proxy class for `copyWith` functionality. This is a callable class and can be used as follows: `instanceOfSkillFile.copyWith(...)`. Additionally contains functions for specific fields e.g. `instanceOfSkillFile.copyWith.fieldName(...)`
class _$SkillFileCWProxyImpl implements _$SkillFileCWProxy {
  const _$SkillFileCWProxyImpl(this._value);

  final SkillFile _value;

  @override
  SkillFile skillId(String? skillId) => this(skillId: skillId);

  @override
  SkillFile revision(int? revision) => this(revision: revision);

  @override
  SkillFile path(String? path) => this(path: path);

  @override
  SkillFile contentType(String? contentType) => this(contentType: contentType);

  @override
  SkillFile sizeBytes(int? sizeBytes) => this(sizeBytes: sizeBytes);

  @override
  SkillFile sha256(String? sha256) => this(sha256: sha256);

  @override
  SkillFile executable(bool? executable) => this(executable: executable);

  @override
  SkillFile createdAt(DateTime? createdAt) => this(createdAt: createdAt);

  @override
  SkillFile approval(SkillScriptApprovalSummary? approval) =>
      this(approval: approval);

  @override
  /// This function **does support** nullification of nullable fields. All `null` values passed to `non-nullable` fields will be ignored. You can also use `SkillFile(...).copyWith.fieldName(...)` to override fields one at a time with nullification support.
  ///
  /// Usage
  /// ```dart
  /// SkillFile(...).copyWith(id: 12, name: "My name")
  /// ````
  SkillFile call({
    Object? skillId = const $CopyWithPlaceholder(),
    Object? revision = const $CopyWithPlaceholder(),
    Object? path = const $CopyWithPlaceholder(),
    Object? contentType = const $CopyWithPlaceholder(),
    Object? sizeBytes = const $CopyWithPlaceholder(),
    Object? sha256 = const $CopyWithPlaceholder(),
    Object? executable = const $CopyWithPlaceholder(),
    Object? createdAt = const $CopyWithPlaceholder(),
    Object? approval = const $CopyWithPlaceholder(),
  }) {
    return SkillFile(
      skillId: skillId == const $CopyWithPlaceholder()
          ? _value.skillId
          // ignore: cast_nullable_to_non_nullable
          : skillId as String?,
      revision: revision == const $CopyWithPlaceholder()
          ? _value.revision
          // ignore: cast_nullable_to_non_nullable
          : revision as int?,
      path: path == const $CopyWithPlaceholder()
          ? _value.path
          // ignore: cast_nullable_to_non_nullable
          : path as String?,
      contentType: contentType == const $CopyWithPlaceholder()
          ? _value.contentType
          // ignore: cast_nullable_to_non_nullable
          : contentType as String?,
      sizeBytes: sizeBytes == const $CopyWithPlaceholder()
          ? _value.sizeBytes
          // ignore: cast_nullable_to_non_nullable
          : sizeBytes as int?,
      sha256: sha256 == const $CopyWithPlaceholder()
          ? _value.sha256
          // ignore: cast_nullable_to_non_nullable
          : sha256 as String?,
      executable: executable == const $CopyWithPlaceholder()
          ? _value.executable
          // ignore: cast_nullable_to_non_nullable
          : executable as bool?,
      createdAt: createdAt == const $CopyWithPlaceholder()
          ? _value.createdAt
          // ignore: cast_nullable_to_non_nullable
          : createdAt as DateTime?,
      approval: approval == const $CopyWithPlaceholder()
          ? _value.approval
          // ignore: cast_nullable_to_non_nullable
          : approval as SkillScriptApprovalSummary?,
    );
  }
}

extension $SkillFileCopyWith on SkillFile {
  /// Returns a callable class that can be used as follows: `instanceOfSkillFile.copyWith(...)` or like so:`instanceOfSkillFile.copyWith.fieldName(...)`.
  // ignore: library_private_types_in_public_api
  _$SkillFileCWProxy get copyWith => _$SkillFileCWProxyImpl(this);
}

// **************************************************************************
// JsonSerializableGenerator
// **************************************************************************

SkillFile _$SkillFileFromJson(Map<String, dynamic> json) => $checkedCreate(
  'SkillFile',
  json,
  ($checkedConvert) {
    final val = SkillFile(
      skillId: $checkedConvert('skill_id', (v) => v as String?),
      revision: $checkedConvert('revision', (v) => (v as num?)?.toInt()),
      path: $checkedConvert('path', (v) => v as String?),
      contentType: $checkedConvert('content_type', (v) => v as String?),
      sizeBytes: $checkedConvert('size_bytes', (v) => (v as num?)?.toInt()),
      sha256: $checkedConvert('sha256', (v) => v as String?),
      executable: $checkedConvert('executable', (v) => v as bool?),
      createdAt: $checkedConvert(
        'created_at',
        (v) => v == null ? null : DateTime.parse(v as String),
      ),
      approval: $checkedConvert(
        'approval',
        (v) => v == null
            ? null
            : SkillScriptApprovalSummary.fromJson(v as Map<String, dynamic>),
      ),
    );
    return val;
  },
  fieldKeyMap: const {
    'skillId': 'skill_id',
    'contentType': 'content_type',
    'sizeBytes': 'size_bytes',
    'createdAt': 'created_at',
  },
);

Map<String, dynamic> _$SkillFileToJson(SkillFile instance) => <String, dynamic>{
  'skill_id': ?instance.skillId,
  'revision': ?instance.revision,
  'path': ?instance.path,
  'content_type': ?instance.contentType,
  'size_bytes': ?instance.sizeBytes,
  'sha256': ?instance.sha256,
  'executable': ?instance.executable,
  'created_at': ?instance.createdAt?.toIso8601String(),
  'approval': ?instance.approval?.toJson(),
};
