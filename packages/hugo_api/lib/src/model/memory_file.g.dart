// GENERATED CODE - DO NOT MODIFY BY HAND

part of 'memory_file.dart';

// **************************************************************************
// CopyWithGenerator
// **************************************************************************

abstract class _$MemoryFileCWProxy {
  MemoryFile botId(String botId);

  MemoryFile path(String path);

  MemoryFile content(String content);

  MemoryFile rev(int rev);

  MemoryFile updatedAt(DateTime updatedAt);

  /// This function **does support** nullification of nullable fields. All `null` values passed to `non-nullable` fields will be ignored. You can also use `MemoryFile(...).copyWith.fieldName(...)` to override fields one at a time with nullification support.
  ///
  /// Usage
  /// ```dart
  /// MemoryFile(...).copyWith(id: 12, name: "My name")
  /// ````
  MemoryFile call({
    String botId,
    String path,
    String content,
    int rev,
    DateTime updatedAt,
  });
}

/// Proxy class for `copyWith` functionality. This is a callable class and can be used as follows: `instanceOfMemoryFile.copyWith(...)`. Additionally contains functions for specific fields e.g. `instanceOfMemoryFile.copyWith.fieldName(...)`
class _$MemoryFileCWProxyImpl implements _$MemoryFileCWProxy {
  const _$MemoryFileCWProxyImpl(this._value);

  final MemoryFile _value;

  @override
  MemoryFile botId(String botId) => this(botId: botId);

  @override
  MemoryFile path(String path) => this(path: path);

  @override
  MemoryFile content(String content) => this(content: content);

  @override
  MemoryFile rev(int rev) => this(rev: rev);

  @override
  MemoryFile updatedAt(DateTime updatedAt) => this(updatedAt: updatedAt);

  @override
  /// This function **does support** nullification of nullable fields. All `null` values passed to `non-nullable` fields will be ignored. You can also use `MemoryFile(...).copyWith.fieldName(...)` to override fields one at a time with nullification support.
  ///
  /// Usage
  /// ```dart
  /// MemoryFile(...).copyWith(id: 12, name: "My name")
  /// ````
  MemoryFile call({
    Object? botId = const $CopyWithPlaceholder(),
    Object? path = const $CopyWithPlaceholder(),
    Object? content = const $CopyWithPlaceholder(),
    Object? rev = const $CopyWithPlaceholder(),
    Object? updatedAt = const $CopyWithPlaceholder(),
  }) {
    return MemoryFile(
      botId: botId == const $CopyWithPlaceholder()
          ? _value.botId
          // ignore: cast_nullable_to_non_nullable
          : botId as String,
      path: path == const $CopyWithPlaceholder()
          ? _value.path
          // ignore: cast_nullable_to_non_nullable
          : path as String,
      content: content == const $CopyWithPlaceholder()
          ? _value.content
          // ignore: cast_nullable_to_non_nullable
          : content as String,
      rev: rev == const $CopyWithPlaceholder()
          ? _value.rev
          // ignore: cast_nullable_to_non_nullable
          : rev as int,
      updatedAt: updatedAt == const $CopyWithPlaceholder()
          ? _value.updatedAt
          // ignore: cast_nullable_to_non_nullable
          : updatedAt as DateTime,
    );
  }
}

extension $MemoryFileCopyWith on MemoryFile {
  /// Returns a callable class that can be used as follows: `instanceOfMemoryFile.copyWith(...)` or like so:`instanceOfMemoryFile.copyWith.fieldName(...)`.
  // ignore: library_private_types_in_public_api
  _$MemoryFileCWProxy get copyWith => _$MemoryFileCWProxyImpl(this);
}

// **************************************************************************
// JsonSerializableGenerator
// **************************************************************************

MemoryFile _$MemoryFileFromJson(Map<String, dynamic> json) =>
    $checkedCreate('MemoryFile', json, ($checkedConvert) {
      $checkKeys(
        json,
        requiredKeys: const ['bot_id', 'path', 'content', 'rev', 'updated_at'],
      );
      final val = MemoryFile(
        botId: $checkedConvert('bot_id', (v) => v as String),
        path: $checkedConvert('path', (v) => v as String),
        content: $checkedConvert('content', (v) => v as String),
        rev: $checkedConvert('rev', (v) => (v as num).toInt()),
        updatedAt: $checkedConvert(
          'updated_at',
          (v) => DateTime.parse(v as String),
        ),
      );
      return val;
    }, fieldKeyMap: const {'botId': 'bot_id', 'updatedAt': 'updated_at'});

Map<String, dynamic> _$MemoryFileToJson(MemoryFile instance) =>
    <String, dynamic>{
      'bot_id': instance.botId,
      'path': instance.path,
      'content': instance.content,
      'rev': instance.rev,
      'updated_at': instance.updatedAt.toIso8601String(),
    };
