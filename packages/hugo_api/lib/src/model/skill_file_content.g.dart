// GENERATED CODE - DO NOT MODIFY BY HAND

part of 'skill_file_content.dart';

// **************************************************************************
// CopyWithGenerator
// **************************************************************************

abstract class _$SkillFileContentCWProxy {
  SkillFileContent skillId(String? skillId);

  SkillFileContent revision(int? revision);

  SkillFileContent path(String? path);

  SkillFileContent contentType(String? contentType);

  SkillFileContent sizeBytes(int? sizeBytes);

  SkillFileContent sha256(String? sha256);

  SkillFileContent executable(bool? executable);

  SkillFileContent encoding(SkillFileContentEncodingEnum? encoding);

  SkillFileContent content(String? content);

  SkillFileContent createdAt(DateTime? createdAt);

  /// This function **does support** nullification of nullable fields. All `null` values passed to `non-nullable` fields will be ignored. You can also use `SkillFileContent(...).copyWith.fieldName(...)` to override fields one at a time with nullification support.
  ///
  /// Usage
  /// ```dart
  /// SkillFileContent(...).copyWith(id: 12, name: "My name")
  /// ````
  SkillFileContent call({
    String? skillId,
    int? revision,
    String? path,
    String? contentType,
    int? sizeBytes,
    String? sha256,
    bool? executable,
    SkillFileContentEncodingEnum? encoding,
    String? content,
    DateTime? createdAt,
  });
}

/// Proxy class for `copyWith` functionality. This is a callable class and can be used as follows: `instanceOfSkillFileContent.copyWith(...)`. Additionally contains functions for specific fields e.g. `instanceOfSkillFileContent.copyWith.fieldName(...)`
class _$SkillFileContentCWProxyImpl implements _$SkillFileContentCWProxy {
  const _$SkillFileContentCWProxyImpl(this._value);

  final SkillFileContent _value;

  @override
  SkillFileContent skillId(String? skillId) => this(skillId: skillId);

  @override
  SkillFileContent revision(int? revision) => this(revision: revision);

  @override
  SkillFileContent path(String? path) => this(path: path);

  @override
  SkillFileContent contentType(String? contentType) =>
      this(contentType: contentType);

  @override
  SkillFileContent sizeBytes(int? sizeBytes) => this(sizeBytes: sizeBytes);

  @override
  SkillFileContent sha256(String? sha256) => this(sha256: sha256);

  @override
  SkillFileContent executable(bool? executable) => this(executable: executable);

  @override
  SkillFileContent encoding(SkillFileContentEncodingEnum? encoding) =>
      this(encoding: encoding);

  @override
  SkillFileContent content(String? content) => this(content: content);

  @override
  SkillFileContent createdAt(DateTime? createdAt) => this(createdAt: createdAt);

  @override
  /// This function **does support** nullification of nullable fields. All `null` values passed to `non-nullable` fields will be ignored. You can also use `SkillFileContent(...).copyWith.fieldName(...)` to override fields one at a time with nullification support.
  ///
  /// Usage
  /// ```dart
  /// SkillFileContent(...).copyWith(id: 12, name: "My name")
  /// ````
  SkillFileContent call({
    Object? skillId = const $CopyWithPlaceholder(),
    Object? revision = const $CopyWithPlaceholder(),
    Object? path = const $CopyWithPlaceholder(),
    Object? contentType = const $CopyWithPlaceholder(),
    Object? sizeBytes = const $CopyWithPlaceholder(),
    Object? sha256 = const $CopyWithPlaceholder(),
    Object? executable = const $CopyWithPlaceholder(),
    Object? encoding = const $CopyWithPlaceholder(),
    Object? content = const $CopyWithPlaceholder(),
    Object? createdAt = const $CopyWithPlaceholder(),
  }) {
    return SkillFileContent(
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
      encoding: encoding == const $CopyWithPlaceholder()
          ? _value.encoding
          // ignore: cast_nullable_to_non_nullable
          : encoding as SkillFileContentEncodingEnum?,
      content: content == const $CopyWithPlaceholder()
          ? _value.content
          // ignore: cast_nullable_to_non_nullable
          : content as String?,
      createdAt: createdAt == const $CopyWithPlaceholder()
          ? _value.createdAt
          // ignore: cast_nullable_to_non_nullable
          : createdAt as DateTime?,
    );
  }
}

extension $SkillFileContentCopyWith on SkillFileContent {
  /// Returns a callable class that can be used as follows: `instanceOfSkillFileContent.copyWith(...)` or like so:`instanceOfSkillFileContent.copyWith.fieldName(...)`.
  // ignore: library_private_types_in_public_api
  _$SkillFileContentCWProxy get copyWith => _$SkillFileContentCWProxyImpl(this);
}

// **************************************************************************
// JsonSerializableGenerator
// **************************************************************************

SkillFileContent _$SkillFileContentFromJson(Map<String, dynamic> json) =>
    $checkedCreate(
      'SkillFileContent',
      json,
      ($checkedConvert) {
        final val = SkillFileContent(
          skillId: $checkedConvert('skill_id', (v) => v as String?),
          revision: $checkedConvert('revision', (v) => (v as num?)?.toInt()),
          path: $checkedConvert('path', (v) => v as String?),
          contentType: $checkedConvert('content_type', (v) => v as String?),
          sizeBytes: $checkedConvert('size_bytes', (v) => (v as num?)?.toInt()),
          sha256: $checkedConvert('sha256', (v) => v as String?),
          executable: $checkedConvert('executable', (v) => v as bool?),
          encoding: $checkedConvert(
            'encoding',
            (v) =>
                $enumDecodeNullable(_$SkillFileContentEncodingEnumEnumMap, v),
          ),
          content: $checkedConvert('content', (v) => v as String?),
          createdAt: $checkedConvert(
            'created_at',
            (v) => v == null ? null : DateTime.parse(v as String),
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

Map<String, dynamic> _$SkillFileContentToJson(SkillFileContent instance) =>
    <String, dynamic>{
      'skill_id': ?instance.skillId,
      'revision': ?instance.revision,
      'path': ?instance.path,
      'content_type': ?instance.contentType,
      'size_bytes': ?instance.sizeBytes,
      'sha256': ?instance.sha256,
      'executable': ?instance.executable,
      'encoding': ?_$SkillFileContentEncodingEnumEnumMap[instance.encoding],
      'content': ?instance.content,
      'created_at': ?instance.createdAt?.toIso8601String(),
    };

const _$SkillFileContentEncodingEnumEnumMap = {
  SkillFileContentEncodingEnum.utf8: 'utf8',
  SkillFileContentEncodingEnum.base64: 'base64',
};
