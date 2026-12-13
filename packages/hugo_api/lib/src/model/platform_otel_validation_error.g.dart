// GENERATED CODE - DO NOT MODIFY BY HAND

part of 'platform_otel_validation_error.dart';

// **************************************************************************
// CopyWithGenerator
// **************************************************************************

abstract class _$PlatformOtelValidationErrorCWProxy {
  PlatformOtelValidationError code(String code);

  PlatformOtelValidationError path(String path);

  PlatformOtelValidationError message(String message);

  /// This function **does support** nullification of nullable fields. All `null` values passed to `non-nullable` fields will be ignored. You can also use `PlatformOtelValidationError(...).copyWith.fieldName(...)` to override fields one at a time with nullification support.
  ///
  /// Usage
  /// ```dart
  /// PlatformOtelValidationError(...).copyWith(id: 12, name: "My name")
  /// ````
  PlatformOtelValidationError call({String code, String path, String message});
}

/// Proxy class for `copyWith` functionality. This is a callable class and can be used as follows: `instanceOfPlatformOtelValidationError.copyWith(...)`. Additionally contains functions for specific fields e.g. `instanceOfPlatformOtelValidationError.copyWith.fieldName(...)`
class _$PlatformOtelValidationErrorCWProxyImpl
    implements _$PlatformOtelValidationErrorCWProxy {
  const _$PlatformOtelValidationErrorCWProxyImpl(this._value);

  final PlatformOtelValidationError _value;

  @override
  PlatformOtelValidationError code(String code) => this(code: code);

  @override
  PlatformOtelValidationError path(String path) => this(path: path);

  @override
  PlatformOtelValidationError message(String message) => this(message: message);

  @override
  /// This function **does support** nullification of nullable fields. All `null` values passed to `non-nullable` fields will be ignored. You can also use `PlatformOtelValidationError(...).copyWith.fieldName(...)` to override fields one at a time with nullification support.
  ///
  /// Usage
  /// ```dart
  /// PlatformOtelValidationError(...).copyWith(id: 12, name: "My name")
  /// ````
  PlatformOtelValidationError call({
    Object? code = const $CopyWithPlaceholder(),
    Object? path = const $CopyWithPlaceholder(),
    Object? message = const $CopyWithPlaceholder(),
  }) {
    return PlatformOtelValidationError(
      code: code == const $CopyWithPlaceholder()
          ? _value.code
          // ignore: cast_nullable_to_non_nullable
          : code as String,
      path: path == const $CopyWithPlaceholder()
          ? _value.path
          // ignore: cast_nullable_to_non_nullable
          : path as String,
      message: message == const $CopyWithPlaceholder()
          ? _value.message
          // ignore: cast_nullable_to_non_nullable
          : message as String,
    );
  }
}

extension $PlatformOtelValidationErrorCopyWith on PlatformOtelValidationError {
  /// Returns a callable class that can be used as follows: `instanceOfPlatformOtelValidationError.copyWith(...)` or like so:`instanceOfPlatformOtelValidationError.copyWith.fieldName(...)`.
  // ignore: library_private_types_in_public_api
  _$PlatformOtelValidationErrorCWProxy get copyWith =>
      _$PlatformOtelValidationErrorCWProxyImpl(this);
}

// **************************************************************************
// JsonSerializableGenerator
// **************************************************************************

PlatformOtelValidationError _$PlatformOtelValidationErrorFromJson(
  Map<String, dynamic> json,
) => $checkedCreate('PlatformOtelValidationError', json, ($checkedConvert) {
  $checkKeys(json, requiredKeys: const ['code', 'path', 'message']);
  final val = PlatformOtelValidationError(
    code: $checkedConvert('code', (v) => v as String),
    path: $checkedConvert('path', (v) => v as String),
    message: $checkedConvert('message', (v) => v as String),
  );
  return val;
});

Map<String, dynamic> _$PlatformOtelValidationErrorToJson(
  PlatformOtelValidationError instance,
) => <String, dynamic>{
  'code': instance.code,
  'path': instance.path,
  'message': instance.message,
};
