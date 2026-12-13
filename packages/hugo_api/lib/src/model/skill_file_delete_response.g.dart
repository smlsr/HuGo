// GENERATED CODE - DO NOT MODIFY BY HAND

part of 'skill_file_delete_response.dart';

// **************************************************************************
// CopyWithGenerator
// **************************************************************************

abstract class _$SkillFileDeleteResponseCWProxy {
  SkillFileDeleteResponse skill(Skill? skill);

  SkillFileDeleteResponse deletedPath(String? deletedPath);

  SkillFileDeleteResponse revision(int? revision);

  SkillFileDeleteResponse bundleDigest(String? bundleDigest);

  /// This function **does support** nullification of nullable fields. All `null` values passed to `non-nullable` fields will be ignored. You can also use `SkillFileDeleteResponse(...).copyWith.fieldName(...)` to override fields one at a time with nullification support.
  ///
  /// Usage
  /// ```dart
  /// SkillFileDeleteResponse(...).copyWith(id: 12, name: "My name")
  /// ````
  SkillFileDeleteResponse call({
    Skill? skill,
    String? deletedPath,
    int? revision,
    String? bundleDigest,
  });
}

/// Proxy class for `copyWith` functionality. This is a callable class and can be used as follows: `instanceOfSkillFileDeleteResponse.copyWith(...)`. Additionally contains functions for specific fields e.g. `instanceOfSkillFileDeleteResponse.copyWith.fieldName(...)`
class _$SkillFileDeleteResponseCWProxyImpl
    implements _$SkillFileDeleteResponseCWProxy {
  const _$SkillFileDeleteResponseCWProxyImpl(this._value);

  final SkillFileDeleteResponse _value;

  @override
  SkillFileDeleteResponse skill(Skill? skill) => this(skill: skill);

  @override
  SkillFileDeleteResponse deletedPath(String? deletedPath) =>
      this(deletedPath: deletedPath);

  @override
  SkillFileDeleteResponse revision(int? revision) => this(revision: revision);

  @override
  SkillFileDeleteResponse bundleDigest(String? bundleDigest) =>
      this(bundleDigest: bundleDigest);

  @override
  /// This function **does support** nullification of nullable fields. All `null` values passed to `non-nullable` fields will be ignored. You can also use `SkillFileDeleteResponse(...).copyWith.fieldName(...)` to override fields one at a time with nullification support.
  ///
  /// Usage
  /// ```dart
  /// SkillFileDeleteResponse(...).copyWith(id: 12, name: "My name")
  /// ````
  SkillFileDeleteResponse call({
    Object? skill = const $CopyWithPlaceholder(),
    Object? deletedPath = const $CopyWithPlaceholder(),
    Object? revision = const $CopyWithPlaceholder(),
    Object? bundleDigest = const $CopyWithPlaceholder(),
  }) {
    return SkillFileDeleteResponse(
      skill: skill == const $CopyWithPlaceholder()
          ? _value.skill
          // ignore: cast_nullable_to_non_nullable
          : skill as Skill?,
      deletedPath: deletedPath == const $CopyWithPlaceholder()
          ? _value.deletedPath
          // ignore: cast_nullable_to_non_nullable
          : deletedPath as String?,
      revision: revision == const $CopyWithPlaceholder()
          ? _value.revision
          // ignore: cast_nullable_to_non_nullable
          : revision as int?,
      bundleDigest: bundleDigest == const $CopyWithPlaceholder()
          ? _value.bundleDigest
          // ignore: cast_nullable_to_non_nullable
          : bundleDigest as String?,
    );
  }
}

extension $SkillFileDeleteResponseCopyWith on SkillFileDeleteResponse {
  /// Returns a callable class that can be used as follows: `instanceOfSkillFileDeleteResponse.copyWith(...)` or like so:`instanceOfSkillFileDeleteResponse.copyWith.fieldName(...)`.
  // ignore: library_private_types_in_public_api
  _$SkillFileDeleteResponseCWProxy get copyWith =>
      _$SkillFileDeleteResponseCWProxyImpl(this);
}

// **************************************************************************
// JsonSerializableGenerator
// **************************************************************************

SkillFileDeleteResponse _$SkillFileDeleteResponseFromJson(
  Map<String, dynamic> json,
) => $checkedCreate(
  'SkillFileDeleteResponse',
  json,
  ($checkedConvert) {
    final val = SkillFileDeleteResponse(
      skill: $checkedConvert(
        'skill',
        (v) => v == null ? null : Skill.fromJson(v as Map<String, dynamic>),
      ),
      deletedPath: $checkedConvert('deleted_path', (v) => v as String?),
      revision: $checkedConvert('revision', (v) => (v as num?)?.toInt()),
      bundleDigest: $checkedConvert('bundle_digest', (v) => v as String?),
    );
    return val;
  },
  fieldKeyMap: const {
    'deletedPath': 'deleted_path',
    'bundleDigest': 'bundle_digest',
  },
);

Map<String, dynamic> _$SkillFileDeleteResponseToJson(
  SkillFileDeleteResponse instance,
) => <String, dynamic>{
  'skill': ?instance.skill?.toJson(),
  'deleted_path': ?instance.deletedPath,
  'revision': ?instance.revision,
  'bundle_digest': ?instance.bundleDigest,
};
