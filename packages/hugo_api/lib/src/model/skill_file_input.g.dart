// GENERATED CODE - DO NOT MODIFY BY HAND

part of 'skill_file_input.dart';

// **************************************************************************
// CopyWithGenerator
// **************************************************************************

abstract class _$SkillFileInputCWProxy {
  SkillFileInput path(String? path);

  SkillFileInput content(String? content);

  SkillFileInput encoding(String? encoding);

  SkillFileInput contentType(String? contentType);

  SkillFileInput executable(bool? executable);

  /// This function **does support** nullification of nullable fields. All `null` values passed to `non-nullable` fields will be ignored. You can also use `SkillFileInput(...).copyWith.fieldName(...)` to override fields one at a time with nullification support.
  ///
  /// Usage
  /// ```dart
  /// SkillFileInput(...).copyWith(id: 12, name: "My name")
  /// ````
  SkillFileInput call({
    String? path,
    String? content,
    String? encoding,
    String? contentType,
    bool? executable,
  });
}

/// Proxy class for `copyWith` functionality. This is a callable class and can be used as follows: `instanceOfSkillFileInput.copyWith(...)`. Additionally contains functions for specific fields e.g. `instanceOfSkillFileInput.copyWith.fieldName(...)`
class _$SkillFileInputCWProxyImpl implements _$SkillFileInputCWProxy {
  const _$SkillFileInputCWProxyImpl(this._value);

  final SkillFileInput _value;

  @override
  SkillFileInput path(String? path) => this(path: path);

  @override
  SkillFileInput content(String? content) => this(content: content);

  @override
  SkillFileInput encoding(String? encoding) => this(encoding: encoding);

  @override
  SkillFileInput contentType(String? contentType) =>
      this(contentType: contentType);

  @override
  SkillFileInput executable(bool? executable) => this(executable: executable);

  @override
  /// This function **does support** nullification of nullable fields. All `null` values passed to `non-nullable` fields will be ignored. You can also use `SkillFileInput(...).copyWith.fieldName(...)` to override fields one at a time with nullification support.
  ///
  /// Usage
  /// ```dart
  /// SkillFileInput(...).copyWith(id: 12, name: "My name")
  /// ````
  SkillFileInput call({
    Object? path = const $CopyWithPlaceholder(),
    Object? content = const $CopyWithPlaceholder(),
    Object? encoding = const $CopyWithPlaceholder(),
    Object? contentType = const $CopyWithPlaceholder(),
    Object? executable = const $CopyWithPlaceholder(),
  }) {
    return SkillFileInput(
      path: path == const $CopyWithPlaceholder()
          ? _value.path
          // ignore: cast_nullable_to_non_nullable
          : path as String?,
      content: content == const $CopyWithPlaceholder()
          ? _value.content
          // ignore: cast_nullable_to_non_nullable
          : content as String?,
      encoding: encoding == const $CopyWithPlaceholder()
          ? _value.encoding
          // ignore: cast_nullable_to_non_nullable
          : encoding as String?,
      contentType: contentType == const $CopyWithPlaceholder()
          ? _value.contentType
          // ignore: cast_nullable_to_non_nullable
          : contentType as String?,
      executable: executable == const $CopyWithPlaceholder()
          ? _value.executable
          // ignore: cast_nullable_to_non_nullable
          : executable as bool?,
    );
  }
}

extension $SkillFileInputCopyWith on SkillFileInput {
  /// Returns a callable class that can be used as follows: `instanceOfSkillFileInput.copyWith(...)` or like so:`instanceOfSkillFileInput.copyWith.fieldName(...)`.
  // ignore: library_private_types_in_public_api
  _$SkillFileInputCWProxy get copyWith => _$SkillFileInputCWProxyImpl(this);
}

// **************************************************************************
// JsonSerializableGenerator
// **************************************************************************

SkillFileInput _$SkillFileInputFromJson(Map<String, dynamic> json) =>
    $checkedCreate('SkillFileInput', json, ($checkedConvert) {
      final val = SkillFileInput(
        path: $checkedConvert('path', (v) => v as String?),
        content: $checkedConvert('content', (v) => v as String?),
        encoding: $checkedConvert('encoding', (v) => v as String?),
        contentType: $checkedConvert('content_type', (v) => v as String?),
        executable: $checkedConvert('executable', (v) => v as bool?),
      );
      return val;
    }, fieldKeyMap: const {'contentType': 'content_type'});

Map<String, dynamic> _$SkillFileInputToJson(SkillFileInput instance) =>
    <String, dynamic>{
      'path': ?instance.path,
      'content': ?instance.content,
      'encoding': ?instance.encoding,
      'content_type': ?instance.contentType,
      'executable': ?instance.executable,
    };
