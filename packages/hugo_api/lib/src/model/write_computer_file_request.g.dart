// GENERATED CODE - DO NOT MODIFY BY HAND

part of 'write_computer_file_request.dart';

// **************************************************************************
// CopyWithGenerator
// **************************************************************************

abstract class _$WriteComputerFileRequestCWProxy {
  WriteComputerFileRequest path(String? path);

  WriteComputerFileRequest content(String? content);

  WriteComputerFileRequest encoding(
    WriteComputerFileRequestEncodingEnum? encoding,
  );

  WriteComputerFileRequest mode(String? mode);

  WriteComputerFileRequest createParents(bool? createParents);

  /// This function **does support** nullification of nullable fields. All `null` values passed to `non-nullable` fields will be ignored. You can also use `WriteComputerFileRequest(...).copyWith.fieldName(...)` to override fields one at a time with nullification support.
  ///
  /// Usage
  /// ```dart
  /// WriteComputerFileRequest(...).copyWith(id: 12, name: "My name")
  /// ````
  WriteComputerFileRequest call({
    String? path,
    String? content,
    WriteComputerFileRequestEncodingEnum? encoding,
    String? mode,
    bool? createParents,
  });
}

/// Proxy class for `copyWith` functionality. This is a callable class and can be used as follows: `instanceOfWriteComputerFileRequest.copyWith(...)`. Additionally contains functions for specific fields e.g. `instanceOfWriteComputerFileRequest.copyWith.fieldName(...)`
class _$WriteComputerFileRequestCWProxyImpl
    implements _$WriteComputerFileRequestCWProxy {
  const _$WriteComputerFileRequestCWProxyImpl(this._value);

  final WriteComputerFileRequest _value;

  @override
  WriteComputerFileRequest path(String? path) => this(path: path);

  @override
  WriteComputerFileRequest content(String? content) => this(content: content);

  @override
  WriteComputerFileRequest encoding(
    WriteComputerFileRequestEncodingEnum? encoding,
  ) => this(encoding: encoding);

  @override
  WriteComputerFileRequest mode(String? mode) => this(mode: mode);

  @override
  WriteComputerFileRequest createParents(bool? createParents) =>
      this(createParents: createParents);

  @override
  /// This function **does support** nullification of nullable fields. All `null` values passed to `non-nullable` fields will be ignored. You can also use `WriteComputerFileRequest(...).copyWith.fieldName(...)` to override fields one at a time with nullification support.
  ///
  /// Usage
  /// ```dart
  /// WriteComputerFileRequest(...).copyWith(id: 12, name: "My name")
  /// ````
  WriteComputerFileRequest call({
    Object? path = const $CopyWithPlaceholder(),
    Object? content = const $CopyWithPlaceholder(),
    Object? encoding = const $CopyWithPlaceholder(),
    Object? mode = const $CopyWithPlaceholder(),
    Object? createParents = const $CopyWithPlaceholder(),
  }) {
    return WriteComputerFileRequest(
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
          : encoding as WriteComputerFileRequestEncodingEnum?,
      mode: mode == const $CopyWithPlaceholder()
          ? _value.mode
          // ignore: cast_nullable_to_non_nullable
          : mode as String?,
      createParents: createParents == const $CopyWithPlaceholder()
          ? _value.createParents
          // ignore: cast_nullable_to_non_nullable
          : createParents as bool?,
    );
  }
}

extension $WriteComputerFileRequestCopyWith on WriteComputerFileRequest {
  /// Returns a callable class that can be used as follows: `instanceOfWriteComputerFileRequest.copyWith(...)` or like so:`instanceOfWriteComputerFileRequest.copyWith.fieldName(...)`.
  // ignore: library_private_types_in_public_api
  _$WriteComputerFileRequestCWProxy get copyWith =>
      _$WriteComputerFileRequestCWProxyImpl(this);
}

// **************************************************************************
// JsonSerializableGenerator
// **************************************************************************

WriteComputerFileRequest _$WriteComputerFileRequestFromJson(
  Map<String, dynamic> json,
) => $checkedCreate(
  'WriteComputerFileRequest',
  json,
  ($checkedConvert) {
    final val = WriteComputerFileRequest(
      path: $checkedConvert('path', (v) => v as String?),
      content: $checkedConvert('content', (v) => v as String?),
      encoding: $checkedConvert(
        'encoding',
        (v) => $enumDecodeNullable(
          _$WriteComputerFileRequestEncodingEnumEnumMap,
          v,
        ),
      ),
      mode: $checkedConvert('mode', (v) => v as String?),
      createParents: $checkedConvert('create_parents', (v) => v as bool?),
    );
    return val;
  },
  fieldKeyMap: const {'createParents': 'create_parents'},
);

Map<String, dynamic> _$WriteComputerFileRequestToJson(
  WriteComputerFileRequest instance,
) => <String, dynamic>{
  'path': ?instance.path,
  'content': ?instance.content,
  'encoding': ?_$WriteComputerFileRequestEncodingEnumEnumMap[instance.encoding],
  'mode': ?instance.mode,
  'create_parents': ?instance.createParents,
};

const _$WriteComputerFileRequestEncodingEnumEnumMap = {
  WriteComputerFileRequestEncodingEnum.utf8: 'utf8',
  WriteComputerFileRequestEncodingEnum.base64: 'base64',
};
