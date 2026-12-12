// GENERATED CODE - DO NOT MODIFY BY HAND

part of 'skill_test_script_status.dart';

// **************************************************************************
// CopyWithGenerator
// **************************************************************************

abstract class _$SkillTestScriptStatusCWProxy {
  SkillTestScriptStatus path(String? path);

  SkillTestScriptStatus sha256(String? sha256);

  SkillTestScriptStatus approved(bool? approved);

  SkillTestScriptStatus runtime(String? runtime);

  /// This function **does support** nullification of nullable fields. All `null` values passed to `non-nullable` fields will be ignored. You can also use `SkillTestScriptStatus(...).copyWith.fieldName(...)` to override fields one at a time with nullification support.
  ///
  /// Usage
  /// ```dart
  /// SkillTestScriptStatus(...).copyWith(id: 12, name: "My name")
  /// ````
  SkillTestScriptStatus call({
    String? path,
    String? sha256,
    bool? approved,
    String? runtime,
  });
}

/// Proxy class for `copyWith` functionality. This is a callable class and can be used as follows: `instanceOfSkillTestScriptStatus.copyWith(...)`. Additionally contains functions for specific fields e.g. `instanceOfSkillTestScriptStatus.copyWith.fieldName(...)`
class _$SkillTestScriptStatusCWProxyImpl
    implements _$SkillTestScriptStatusCWProxy {
  const _$SkillTestScriptStatusCWProxyImpl(this._value);

  final SkillTestScriptStatus _value;

  @override
  SkillTestScriptStatus path(String? path) => this(path: path);

  @override
  SkillTestScriptStatus sha256(String? sha256) => this(sha256: sha256);

  @override
  SkillTestScriptStatus approved(bool? approved) => this(approved: approved);

  @override
  SkillTestScriptStatus runtime(String? runtime) => this(runtime: runtime);

  @override
  /// This function **does support** nullification of nullable fields. All `null` values passed to `non-nullable` fields will be ignored. You can also use `SkillTestScriptStatus(...).copyWith.fieldName(...)` to override fields one at a time with nullification support.
  ///
  /// Usage
  /// ```dart
  /// SkillTestScriptStatus(...).copyWith(id: 12, name: "My name")
  /// ````
  SkillTestScriptStatus call({
    Object? path = const $CopyWithPlaceholder(),
    Object? sha256 = const $CopyWithPlaceholder(),
    Object? approved = const $CopyWithPlaceholder(),
    Object? runtime = const $CopyWithPlaceholder(),
  }) {
    return SkillTestScriptStatus(
      path: path == const $CopyWithPlaceholder()
          ? _value.path
          // ignore: cast_nullable_to_non_nullable
          : path as String?,
      sha256: sha256 == const $CopyWithPlaceholder()
          ? _value.sha256
          // ignore: cast_nullable_to_non_nullable
          : sha256 as String?,
      approved: approved == const $CopyWithPlaceholder()
          ? _value.approved
          // ignore: cast_nullable_to_non_nullable
          : approved as bool?,
      runtime: runtime == const $CopyWithPlaceholder()
          ? _value.runtime
          // ignore: cast_nullable_to_non_nullable
          : runtime as String?,
    );
  }
}

extension $SkillTestScriptStatusCopyWith on SkillTestScriptStatus {
  /// Returns a callable class that can be used as follows: `instanceOfSkillTestScriptStatus.copyWith(...)` or like so:`instanceOfSkillTestScriptStatus.copyWith.fieldName(...)`.
  // ignore: library_private_types_in_public_api
  _$SkillTestScriptStatusCWProxy get copyWith =>
      _$SkillTestScriptStatusCWProxyImpl(this);
}

// **************************************************************************
// JsonSerializableGenerator
// **************************************************************************

SkillTestScriptStatus _$SkillTestScriptStatusFromJson(
  Map<String, dynamic> json,
) => $checkedCreate('SkillTestScriptStatus', json, ($checkedConvert) {
  final val = SkillTestScriptStatus(
    path: $checkedConvert('path', (v) => v as String?),
    sha256: $checkedConvert('sha256', (v) => v as String?),
    approved: $checkedConvert('approved', (v) => v as bool?),
    runtime: $checkedConvert('runtime', (v) => v as String?),
  );
  return val;
});

Map<String, dynamic> _$SkillTestScriptStatusToJson(
  SkillTestScriptStatus instance,
) => <String, dynamic>{
  'path': ?instance.path,
  'sha256': ?instance.sha256,
  'approved': ?instance.approved,
  'runtime': ?instance.runtime,
};
