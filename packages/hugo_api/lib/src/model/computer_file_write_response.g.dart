// GENERATED CODE - DO NOT MODIFY BY HAND

part of 'computer_file_write_response.dart';

// **************************************************************************
// CopyWithGenerator
// **************************************************************************

abstract class _$ComputerFileWriteResponseCWProxy {
  ComputerFileWriteResponse computerId(String computerId);

  ComputerFileWriteResponse path(String path);

  ComputerFileWriteResponse bytesWritten(int bytesWritten);

  ComputerFileWriteResponse mode(String? mode);

  ComputerFileWriteResponse auditEventId(String? auditEventId);

  /// This function **does support** nullification of nullable fields. All `null` values passed to `non-nullable` fields will be ignored. You can also use `ComputerFileWriteResponse(...).copyWith.fieldName(...)` to override fields one at a time with nullification support.
  ///
  /// Usage
  /// ```dart
  /// ComputerFileWriteResponse(...).copyWith(id: 12, name: "My name")
  /// ````
  ComputerFileWriteResponse call({
    String computerId,
    String path,
    int bytesWritten,
    String? mode,
    String? auditEventId,
  });
}

/// Proxy class for `copyWith` functionality. This is a callable class and can be used as follows: `instanceOfComputerFileWriteResponse.copyWith(...)`. Additionally contains functions for specific fields e.g. `instanceOfComputerFileWriteResponse.copyWith.fieldName(...)`
class _$ComputerFileWriteResponseCWProxyImpl
    implements _$ComputerFileWriteResponseCWProxy {
  const _$ComputerFileWriteResponseCWProxyImpl(this._value);

  final ComputerFileWriteResponse _value;

  @override
  ComputerFileWriteResponse computerId(String computerId) =>
      this(computerId: computerId);

  @override
  ComputerFileWriteResponse path(String path) => this(path: path);

  @override
  ComputerFileWriteResponse bytesWritten(int bytesWritten) =>
      this(bytesWritten: bytesWritten);

  @override
  ComputerFileWriteResponse mode(String? mode) => this(mode: mode);

  @override
  ComputerFileWriteResponse auditEventId(String? auditEventId) =>
      this(auditEventId: auditEventId);

  @override
  /// This function **does support** nullification of nullable fields. All `null` values passed to `non-nullable` fields will be ignored. You can also use `ComputerFileWriteResponse(...).copyWith.fieldName(...)` to override fields one at a time with nullification support.
  ///
  /// Usage
  /// ```dart
  /// ComputerFileWriteResponse(...).copyWith(id: 12, name: "My name")
  /// ````
  ComputerFileWriteResponse call({
    Object? computerId = const $CopyWithPlaceholder(),
    Object? path = const $CopyWithPlaceholder(),
    Object? bytesWritten = const $CopyWithPlaceholder(),
    Object? mode = const $CopyWithPlaceholder(),
    Object? auditEventId = const $CopyWithPlaceholder(),
  }) {
    return ComputerFileWriteResponse(
      computerId: computerId == const $CopyWithPlaceholder()
          ? _value.computerId
          // ignore: cast_nullable_to_non_nullable
          : computerId as String,
      path: path == const $CopyWithPlaceholder()
          ? _value.path
          // ignore: cast_nullable_to_non_nullable
          : path as String,
      bytesWritten: bytesWritten == const $CopyWithPlaceholder()
          ? _value.bytesWritten
          // ignore: cast_nullable_to_non_nullable
          : bytesWritten as int,
      mode: mode == const $CopyWithPlaceholder()
          ? _value.mode
          // ignore: cast_nullable_to_non_nullable
          : mode as String?,
      auditEventId: auditEventId == const $CopyWithPlaceholder()
          ? _value.auditEventId
          // ignore: cast_nullable_to_non_nullable
          : auditEventId as String?,
    );
  }
}

extension $ComputerFileWriteResponseCopyWith on ComputerFileWriteResponse {
  /// Returns a callable class that can be used as follows: `instanceOfComputerFileWriteResponse.copyWith(...)` or like so:`instanceOfComputerFileWriteResponse.copyWith.fieldName(...)`.
  // ignore: library_private_types_in_public_api
  _$ComputerFileWriteResponseCWProxy get copyWith =>
      _$ComputerFileWriteResponseCWProxyImpl(this);
}

// **************************************************************************
// JsonSerializableGenerator
// **************************************************************************

ComputerFileWriteResponse _$ComputerFileWriteResponseFromJson(
  Map<String, dynamic> json,
) => $checkedCreate(
  'ComputerFileWriteResponse',
  json,
  ($checkedConvert) {
    $checkKeys(
      json,
      requiredKeys: const ['computer_id', 'path', 'bytes_written'],
    );
    final val = ComputerFileWriteResponse(
      computerId: $checkedConvert('computer_id', (v) => v as String),
      path: $checkedConvert('path', (v) => v as String),
      bytesWritten: $checkedConvert('bytes_written', (v) => (v as num).toInt()),
      mode: $checkedConvert('mode', (v) => v as String?),
      auditEventId: $checkedConvert('audit_event_id', (v) => v as String?),
    );
    return val;
  },
  fieldKeyMap: const {
    'computerId': 'computer_id',
    'bytesWritten': 'bytes_written',
    'auditEventId': 'audit_event_id',
  },
);

Map<String, dynamic> _$ComputerFileWriteResponseToJson(
  ComputerFileWriteResponse instance,
) => <String, dynamic>{
  'computer_id': instance.computerId,
  'path': instance.path,
  'bytes_written': instance.bytesWritten,
  'mode': ?instance.mode,
  'audit_event_id': ?instance.auditEventId,
};
