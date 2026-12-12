// GENERATED CODE - DO NOT MODIFY BY HAND

part of 'skill_file_put_request.dart';

// **************************************************************************
// CopyWithGenerator
// **************************************************************************

abstract class _$SkillFilePutRequestCWProxy {
  SkillFilePutRequest path(String? path);

  SkillFilePutRequest content(String? content);

  SkillFilePutRequest encoding(SkillFilePutRequestEncodingEnum? encoding);

  SkillFilePutRequest contentType(String? contentType);

  SkillFilePutRequest executable(bool? executable);

  SkillFilePutRequest baseRevision(int? baseRevision);

  SkillFilePutRequest deviceId(String? deviceId);

  /// This function **does support** nullification of nullable fields. All `null` values passed to `non-nullable` fields will be ignored. You can also use `SkillFilePutRequest(...).copyWith.fieldName(...)` to override fields one at a time with nullification support.
  ///
  /// Usage
  /// ```dart
  /// SkillFilePutRequest(...).copyWith(id: 12, name: "My name")
  /// ````
  SkillFilePutRequest call({
    String? path,
    String? content,
    SkillFilePutRequestEncodingEnum? encoding,
    String? contentType,
    bool? executable,
    int? baseRevision,
    String? deviceId,
  });
}

/// Proxy class for `copyWith` functionality. This is a callable class and can be used as follows: `instanceOfSkillFilePutRequest.copyWith(...)`. Additionally contains functions for specific fields e.g. `instanceOfSkillFilePutRequest.copyWith.fieldName(...)`
class _$SkillFilePutRequestCWProxyImpl implements _$SkillFilePutRequestCWProxy {
  const _$SkillFilePutRequestCWProxyImpl(this._value);

  final SkillFilePutRequest _value;

  @override
  SkillFilePutRequest path(String? path) => this(path: path);

  @override
  SkillFilePutRequest content(String? content) => this(content: content);

  @override
  SkillFilePutRequest encoding(SkillFilePutRequestEncodingEnum? encoding) =>
      this(encoding: encoding);

  @override
  SkillFilePutRequest contentType(String? contentType) =>
      this(contentType: contentType);

  @override
  SkillFilePutRequest executable(bool? executable) =>
      this(executable: executable);

  @override
  SkillFilePutRequest baseRevision(int? baseRevision) =>
      this(baseRevision: baseRevision);

  @override
  SkillFilePutRequest deviceId(String? deviceId) => this(deviceId: deviceId);

  @override
  /// This function **does support** nullification of nullable fields. All `null` values passed to `non-nullable` fields will be ignored. You can also use `SkillFilePutRequest(...).copyWith.fieldName(...)` to override fields one at a time with nullification support.
  ///
  /// Usage
  /// ```dart
  /// SkillFilePutRequest(...).copyWith(id: 12, name: "My name")
  /// ````
  SkillFilePutRequest call({
    Object? path = const $CopyWithPlaceholder(),
    Object? content = const $CopyWithPlaceholder(),
    Object? encoding = const $CopyWithPlaceholder(),
    Object? contentType = const $CopyWithPlaceholder(),
    Object? executable = const $CopyWithPlaceholder(),
    Object? baseRevision = const $CopyWithPlaceholder(),
    Object? deviceId = const $CopyWithPlaceholder(),
  }) {
    return SkillFilePutRequest(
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
          : encoding as SkillFilePutRequestEncodingEnum?,
      contentType: contentType == const $CopyWithPlaceholder()
          ? _value.contentType
          // ignore: cast_nullable_to_non_nullable
          : contentType as String?,
      executable: executable == const $CopyWithPlaceholder()
          ? _value.executable
          // ignore: cast_nullable_to_non_nullable
          : executable as bool?,
      baseRevision: baseRevision == const $CopyWithPlaceholder()
          ? _value.baseRevision
          // ignore: cast_nullable_to_non_nullable
          : baseRevision as int?,
      deviceId: deviceId == const $CopyWithPlaceholder()
          ? _value.deviceId
          // ignore: cast_nullable_to_non_nullable
          : deviceId as String?,
    );
  }
}

extension $SkillFilePutRequestCopyWith on SkillFilePutRequest {
  /// Returns a callable class that can be used as follows: `instanceOfSkillFilePutRequest.copyWith(...)` or like so:`instanceOfSkillFilePutRequest.copyWith.fieldName(...)`.
  // ignore: library_private_types_in_public_api
  _$SkillFilePutRequestCWProxy get copyWith =>
      _$SkillFilePutRequestCWProxyImpl(this);
}

// **************************************************************************
// JsonSerializableGenerator
// **************************************************************************

SkillFilePutRequest _$SkillFilePutRequestFromJson(Map<String, dynamic> json) =>
    $checkedCreate(
      'SkillFilePutRequest',
      json,
      ($checkedConvert) {
        final val = SkillFilePutRequest(
          path: $checkedConvert('path', (v) => v as String?),
          content: $checkedConvert('content', (v) => v as String?),
          encoding: $checkedConvert(
            'encoding',
            (v) => $enumDecodeNullable(
              _$SkillFilePutRequestEncodingEnumEnumMap,
              v,
            ),
          ),
          contentType: $checkedConvert('content_type', (v) => v as String?),
          executable: $checkedConvert('executable', (v) => v as bool?),
          baseRevision: $checkedConvert(
            'base_revision',
            (v) => (v as num?)?.toInt(),
          ),
          deviceId: $checkedConvert('device_id', (v) => v as String?),
        );
        return val;
      },
      fieldKeyMap: const {
        'contentType': 'content_type',
        'baseRevision': 'base_revision',
        'deviceId': 'device_id',
      },
    );

Map<String, dynamic> _$SkillFilePutRequestToJson(
  SkillFilePutRequest instance,
) => <String, dynamic>{
  'path': ?instance.path,
  'content': ?instance.content,
  'encoding': ?_$SkillFilePutRequestEncodingEnumEnumMap[instance.encoding],
  'content_type': ?instance.contentType,
  'executable': ?instance.executable,
  'base_revision': ?instance.baseRevision,
  'device_id': ?instance.deviceId,
};

const _$SkillFilePutRequestEncodingEnumEnumMap = {
  SkillFilePutRequestEncodingEnum.utf8: 'utf8',
  SkillFilePutRequestEncodingEnum.base64: 'base64',
};
