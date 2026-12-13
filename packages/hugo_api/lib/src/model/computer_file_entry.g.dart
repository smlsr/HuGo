// GENERATED CODE - DO NOT MODIFY BY HAND

part of 'computer_file_entry.dart';

// **************************************************************************
// CopyWithGenerator
// **************************************************************************

abstract class _$ComputerFileEntryCWProxy {
  ComputerFileEntry path(String path);

  ComputerFileEntry name(String name);

  ComputerFileEntry isDir(bool isDir);

  ComputerFileEntry size(int size);

  ComputerFileEntry mode(String mode);

  ComputerFileEntry modTime(DateTime modTime);

  /// This function **does support** nullification of nullable fields. All `null` values passed to `non-nullable` fields will be ignored. You can also use `ComputerFileEntry(...).copyWith.fieldName(...)` to override fields one at a time with nullification support.
  ///
  /// Usage
  /// ```dart
  /// ComputerFileEntry(...).copyWith(id: 12, name: "My name")
  /// ````
  ComputerFileEntry call({
    String path,
    String name,
    bool isDir,
    int size,
    String mode,
    DateTime modTime,
  });
}

/// Proxy class for `copyWith` functionality. This is a callable class and can be used as follows: `instanceOfComputerFileEntry.copyWith(...)`. Additionally contains functions for specific fields e.g. `instanceOfComputerFileEntry.copyWith.fieldName(...)`
class _$ComputerFileEntryCWProxyImpl implements _$ComputerFileEntryCWProxy {
  const _$ComputerFileEntryCWProxyImpl(this._value);

  final ComputerFileEntry _value;

  @override
  ComputerFileEntry path(String path) => this(path: path);

  @override
  ComputerFileEntry name(String name) => this(name: name);

  @override
  ComputerFileEntry isDir(bool isDir) => this(isDir: isDir);

  @override
  ComputerFileEntry size(int size) => this(size: size);

  @override
  ComputerFileEntry mode(String mode) => this(mode: mode);

  @override
  ComputerFileEntry modTime(DateTime modTime) => this(modTime: modTime);

  @override
  /// This function **does support** nullification of nullable fields. All `null` values passed to `non-nullable` fields will be ignored. You can also use `ComputerFileEntry(...).copyWith.fieldName(...)` to override fields one at a time with nullification support.
  ///
  /// Usage
  /// ```dart
  /// ComputerFileEntry(...).copyWith(id: 12, name: "My name")
  /// ````
  ComputerFileEntry call({
    Object? path = const $CopyWithPlaceholder(),
    Object? name = const $CopyWithPlaceholder(),
    Object? isDir = const $CopyWithPlaceholder(),
    Object? size = const $CopyWithPlaceholder(),
    Object? mode = const $CopyWithPlaceholder(),
    Object? modTime = const $CopyWithPlaceholder(),
  }) {
    return ComputerFileEntry(
      path: path == const $CopyWithPlaceholder()
          ? _value.path
          // ignore: cast_nullable_to_non_nullable
          : path as String,
      name: name == const $CopyWithPlaceholder()
          ? _value.name
          // ignore: cast_nullable_to_non_nullable
          : name as String,
      isDir: isDir == const $CopyWithPlaceholder()
          ? _value.isDir
          // ignore: cast_nullable_to_non_nullable
          : isDir as bool,
      size: size == const $CopyWithPlaceholder()
          ? _value.size
          // ignore: cast_nullable_to_non_nullable
          : size as int,
      mode: mode == const $CopyWithPlaceholder()
          ? _value.mode
          // ignore: cast_nullable_to_non_nullable
          : mode as String,
      modTime: modTime == const $CopyWithPlaceholder()
          ? _value.modTime
          // ignore: cast_nullable_to_non_nullable
          : modTime as DateTime,
    );
  }
}

extension $ComputerFileEntryCopyWith on ComputerFileEntry {
  /// Returns a callable class that can be used as follows: `instanceOfComputerFileEntry.copyWith(...)` or like so:`instanceOfComputerFileEntry.copyWith.fieldName(...)`.
  // ignore: library_private_types_in_public_api
  _$ComputerFileEntryCWProxy get copyWith =>
      _$ComputerFileEntryCWProxyImpl(this);
}

// **************************************************************************
// JsonSerializableGenerator
// **************************************************************************

ComputerFileEntry _$ComputerFileEntryFromJson(Map<String, dynamic> json) =>
    $checkedCreate(
      'ComputerFileEntry',
      json,
      ($checkedConvert) {
        $checkKeys(
          json,
          requiredKeys: const [
            'path',
            'name',
            'is_dir',
            'size',
            'mode',
            'mod_time',
          ],
        );
        final val = ComputerFileEntry(
          path: $checkedConvert('path', (v) => v as String),
          name: $checkedConvert('name', (v) => v as String),
          isDir: $checkedConvert('is_dir', (v) => v as bool),
          size: $checkedConvert('size', (v) => (v as num).toInt()),
          mode: $checkedConvert('mode', (v) => v as String),
          modTime: $checkedConvert(
            'mod_time',
            (v) => DateTime.parse(v as String),
          ),
        );
        return val;
      },
      fieldKeyMap: const {'isDir': 'is_dir', 'modTime': 'mod_time'},
    );

Map<String, dynamic> _$ComputerFileEntryToJson(ComputerFileEntry instance) =>
    <String, dynamic>{
      'path': instance.path,
      'name': instance.name,
      'is_dir': instance.isDir,
      'size': instance.size,
      'mode': instance.mode,
      'mod_time': instance.modTime.toIso8601String(),
    };
