// GENERATED CODE - DO NOT MODIFY BY HAND

part of 'skill_file_put_response.dart';

// **************************************************************************
// CopyWithGenerator
// **************************************************************************

abstract class _$SkillFilePutResponseCWProxy {
  SkillFilePutResponse skill(Skill? skill);

  SkillFilePutResponse file(SkillFile? file);

  SkillFilePutResponse revision(int? revision);

  SkillFilePutResponse bundleDigest(String? bundleDigest);

  /// This function **does support** nullification of nullable fields. All `null` values passed to `non-nullable` fields will be ignored. You can also use `SkillFilePutResponse(...).copyWith.fieldName(...)` to override fields one at a time with nullification support.
  ///
  /// Usage
  /// ```dart
  /// SkillFilePutResponse(...).copyWith(id: 12, name: "My name")
  /// ````
  SkillFilePutResponse call({
    Skill? skill,
    SkillFile? file,
    int? revision,
    String? bundleDigest,
  });
}

/// Proxy class for `copyWith` functionality. This is a callable class and can be used as follows: `instanceOfSkillFilePutResponse.copyWith(...)`. Additionally contains functions for specific fields e.g. `instanceOfSkillFilePutResponse.copyWith.fieldName(...)`
class _$SkillFilePutResponseCWProxyImpl
    implements _$SkillFilePutResponseCWProxy {
  const _$SkillFilePutResponseCWProxyImpl(this._value);

  final SkillFilePutResponse _value;

  @override
  SkillFilePutResponse skill(Skill? skill) => this(skill: skill);

  @override
  SkillFilePutResponse file(SkillFile? file) => this(file: file);

  @override
  SkillFilePutResponse revision(int? revision) => this(revision: revision);

  @override
  SkillFilePutResponse bundleDigest(String? bundleDigest) =>
      this(bundleDigest: bundleDigest);

  @override
  /// This function **does support** nullification of nullable fields. All `null` values passed to `non-nullable` fields will be ignored. You can also use `SkillFilePutResponse(...).copyWith.fieldName(...)` to override fields one at a time with nullification support.
  ///
  /// Usage
  /// ```dart
  /// SkillFilePutResponse(...).copyWith(id: 12, name: "My name")
  /// ````
  SkillFilePutResponse call({
    Object? skill = const $CopyWithPlaceholder(),
    Object? file = const $CopyWithPlaceholder(),
    Object? revision = const $CopyWithPlaceholder(),
    Object? bundleDigest = const $CopyWithPlaceholder(),
  }) {
    return SkillFilePutResponse(
      skill: skill == const $CopyWithPlaceholder()
          ? _value.skill
          // ignore: cast_nullable_to_non_nullable
          : skill as Skill?,
      file: file == const $CopyWithPlaceholder()
          ? _value.file
          // ignore: cast_nullable_to_non_nullable
          : file as SkillFile?,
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

extension $SkillFilePutResponseCopyWith on SkillFilePutResponse {
  /// Returns a callable class that can be used as follows: `instanceOfSkillFilePutResponse.copyWith(...)` or like so:`instanceOfSkillFilePutResponse.copyWith.fieldName(...)`.
  // ignore: library_private_types_in_public_api
  _$SkillFilePutResponseCWProxy get copyWith =>
      _$SkillFilePutResponseCWProxyImpl(this);
}

// **************************************************************************
// JsonSerializableGenerator
// **************************************************************************

SkillFilePutResponse _$SkillFilePutResponseFromJson(
  Map<String, dynamic> json,
) => $checkedCreate('SkillFilePutResponse', json, ($checkedConvert) {
  final val = SkillFilePutResponse(
    skill: $checkedConvert(
      'skill',
      (v) => v == null ? null : Skill.fromJson(v as Map<String, dynamic>),
    ),
    file: $checkedConvert(
      'file',
      (v) => v == null ? null : SkillFile.fromJson(v as Map<String, dynamic>),
    ),
    revision: $checkedConvert('revision', (v) => (v as num?)?.toInt()),
    bundleDigest: $checkedConvert('bundle_digest', (v) => v as String?),
  );
  return val;
}, fieldKeyMap: const {'bundleDigest': 'bundle_digest'});

Map<String, dynamic> _$SkillFilePutResponseToJson(
  SkillFilePutResponse instance,
) => <String, dynamic>{
  'skill': ?instance.skill?.toJson(),
  'file': ?instance.file?.toJson(),
  'revision': ?instance.revision,
  'bundle_digest': ?instance.bundleDigest,
};
