// GENERATED CODE - DO NOT MODIFY BY HAND

part of 'computer_file_content.dart';

// **************************************************************************
// CopyWithGenerator
// **************************************************************************

abstract class _$ComputerFileContentCWProxy {
  ComputerFileContent computerId(String computerId);

  ComputerFileContent path(String path);

  ComputerFileContent encoding(ComputerFileContentEncodingEnum encoding);

  ComputerFileContent content(String content);

  ComputerFileContent size(int size);

  ComputerFileContent offset(int? offset);

  ComputerFileContent truncated(bool? truncated);

  ComputerFileContent eof(bool eof);

  /// This function **does support** nullification of nullable fields. All `null` values passed to `non-nullable` fields will be ignored. You can also use `ComputerFileContent(...).copyWith.fieldName(...)` to override fields one at a time with nullification support.
  ///
  /// Usage
  /// ```dart
  /// ComputerFileContent(...).copyWith(id: 12, name: "My name")
  /// ````
  ComputerFileContent call({
    String computerId,
    String path,
    ComputerFileContentEncodingEnum encoding,
    String content,
    int size,
    int? offset,
    bool? truncated,
    bool eof,
  });
}

/// Proxy class for `copyWith` functionality. This is a callable class and can be used as follows: `instanceOfComputerFileContent.copyWith(...)`. Additionally contains functions for specific fields e.g. `instanceOfComputerFileContent.copyWith.fieldName(...)`
class _$ComputerFileContentCWProxyImpl implements _$ComputerFileContentCWProxy {
  const _$ComputerFileContentCWProxyImpl(this._value);

  final ComputerFileContent _value;

  @override
  ComputerFileContent computerId(String computerId) =>
      this(computerId: computerId);

  @override
  ComputerFileContent path(String path) => this(path: path);

  @override
  ComputerFileContent encoding(ComputerFileContentEncodingEnum encoding) =>
      this(encoding: encoding);

  @override
  ComputerFileContent content(String content) => this(content: content);

  @override
  ComputerFileContent size(int size) => this(size: size);

  @override
  ComputerFileContent offset(int? offset) => this(offset: offset);

  @override
  ComputerFileContent truncated(bool? truncated) => this(truncated: truncated);

  @override
  ComputerFileContent eof(bool eof) => this(eof: eof);

  @override
  /// This function **does support** nullification of nullable fields. All `null` values passed to `non-nullable` fields will be ignored. You can also use `ComputerFileContent(...).copyWith.fieldName(...)` to override fields one at a time with nullification support.
  ///
  /// Usage
  /// ```dart
  /// ComputerFileContent(...).copyWith(id: 12, name: "My name")
  /// ````
  ComputerFileContent call({
    Object? computerId = const $CopyWithPlaceholder(),
    Object? path = const $CopyWithPlaceholder(),
    Object? encoding = const $CopyWithPlaceholder(),
    Object? content = const $CopyWithPlaceholder(),
    Object? size = const $CopyWithPlaceholder(),
    Object? offset = const $CopyWithPlaceholder(),
    Object? truncated = const $CopyWithPlaceholder(),
    Object? eof = const $CopyWithPlaceholder(),
  }) {
    return ComputerFileContent(
      computerId: computerId == const $CopyWithPlaceholder()
          ? _value.computerId
          // ignore: cast_nullable_to_non_nullable
          : computerId as String,
      path: path == const $CopyWithPlaceholder()
          ? _value.path
          // ignore: cast_nullable_to_non_nullable
          : path as String,
      encoding: encoding == const $CopyWithPlaceholder()
          ? _value.encoding
          // ignore: cast_nullable_to_non_nullable
          : encoding as ComputerFileContentEncodingEnum,
      content: content == const $CopyWithPlaceholder()
          ? _value.content
          // ignore: cast_nullable_to_non_nullable
          : content as String,
      size: size == const $CopyWithPlaceholder()
          ? _value.size
          // ignore: cast_nullable_to_non_nullable
          : size as int,
      offset: offset == const $CopyWithPlaceholder()
          ? _value.offset
          // ignore: cast_nullable_to_non_nullable
          : offset as int?,
      truncated: truncated == const $CopyWithPlaceholder()
          ? _value.truncated
          // ignore: cast_nullable_to_non_nullable
          : truncated as bool?,
      eof: eof == const $CopyWithPlaceholder()
          ? _value.eof
          // ignore: cast_nullable_to_non_nullable
          : eof as bool,
    );
  }
}

extension $ComputerFileContentCopyWith on ComputerFileContent {
  /// Returns a callable class that can be used as follows: `instanceOfComputerFileContent.copyWith(...)` or like so:`instanceOfComputerFileContent.copyWith.fieldName(...)`.
  // ignore: library_private_types_in_public_api
  _$ComputerFileContentCWProxy get copyWith =>
      _$ComputerFileContentCWProxyImpl(this);
}

// **************************************************************************
// JsonSerializableGenerator
// **************************************************************************

ComputerFileContent _$ComputerFileContentFromJson(Map<String, dynamic> json) =>
    $checkedCreate('ComputerFileContent', json, ($checkedConvert) {
      $checkKeys(
        json,
        requiredKeys: const [
          'computer_id',
          'path',
          'encoding',
          'content',
          'size',
          'eof',
        ],
      );
      final val = ComputerFileContent(
        computerId: $checkedConvert('computer_id', (v) => v as String),
        path: $checkedConvert('path', (v) => v as String),
        encoding: $checkedConvert(
          'encoding',
          (v) => $enumDecode(_$ComputerFileContentEncodingEnumEnumMap, v),
        ),
        content: $checkedConvert('content', (v) => v as String),
        size: $checkedConvert('size', (v) => (v as num).toInt()),
        offset: $checkedConvert('offset', (v) => (v as num?)?.toInt()),
        truncated: $checkedConvert('truncated', (v) => v as bool?),
        eof: $checkedConvert('eof', (v) => v as bool),
      );
      return val;
    }, fieldKeyMap: const {'computerId': 'computer_id'});

Map<String, dynamic> _$ComputerFileContentToJson(
  ComputerFileContent instance,
) => <String, dynamic>{
  'computer_id': instance.computerId,
  'path': instance.path,
  'encoding': _$ComputerFileContentEncodingEnumEnumMap[instance.encoding]!,
  'content': instance.content,
  'size': instance.size,
  'offset': ?instance.offset,
  'truncated': ?instance.truncated,
  'eof': instance.eof,
};

const _$ComputerFileContentEncodingEnumEnumMap = {
  ComputerFileContentEncodingEnum.utf8: 'utf8',
  ComputerFileContentEncodingEnum.base64: 'base64',
};
