// GENERATED CODE - DO NOT MODIFY BY HAND

part of 'scim_patch_operation.dart';

// **************************************************************************
// CopyWithGenerator
// **************************************************************************

abstract class _$ScimPatchOperationCWProxy {
  ScimPatchOperation op(String? op);

  ScimPatchOperation path(String? path);

  ScimPatchOperation value(Object? value);

  /// This function **does support** nullification of nullable fields. All `null` values passed to `non-nullable` fields will be ignored. You can also use `ScimPatchOperation(...).copyWith.fieldName(...)` to override fields one at a time with nullification support.
  ///
  /// Usage
  /// ```dart
  /// ScimPatchOperation(...).copyWith(id: 12, name: "My name")
  /// ````
  ScimPatchOperation call({String? op, String? path, Object? value});
}

/// Proxy class for `copyWith` functionality. This is a callable class and can be used as follows: `instanceOfScimPatchOperation.copyWith(...)`. Additionally contains functions for specific fields e.g. `instanceOfScimPatchOperation.copyWith.fieldName(...)`
class _$ScimPatchOperationCWProxyImpl implements _$ScimPatchOperationCWProxy {
  const _$ScimPatchOperationCWProxyImpl(this._value);

  final ScimPatchOperation _value;

  @override
  ScimPatchOperation op(String? op) => this(op: op);

  @override
  ScimPatchOperation path(String? path) => this(path: path);

  @override
  ScimPatchOperation value(Object? value) => this(value: value);

  @override
  /// This function **does support** nullification of nullable fields. All `null` values passed to `non-nullable` fields will be ignored. You can also use `ScimPatchOperation(...).copyWith.fieldName(...)` to override fields one at a time with nullification support.
  ///
  /// Usage
  /// ```dart
  /// ScimPatchOperation(...).copyWith(id: 12, name: "My name")
  /// ````
  ScimPatchOperation call({
    Object? op = const $CopyWithPlaceholder(),
    Object? path = const $CopyWithPlaceholder(),
    Object? value = const $CopyWithPlaceholder(),
  }) {
    return ScimPatchOperation(
      op: op == const $CopyWithPlaceholder()
          ? _value.op
          // ignore: cast_nullable_to_non_nullable
          : op as String?,
      path: path == const $CopyWithPlaceholder()
          ? _value.path
          // ignore: cast_nullable_to_non_nullable
          : path as String?,
      value: value == const $CopyWithPlaceholder()
          ? _value.value
          // ignore: cast_nullable_to_non_nullable
          : value as Object?,
    );
  }
}

extension $ScimPatchOperationCopyWith on ScimPatchOperation {
  /// Returns a callable class that can be used as follows: `instanceOfScimPatchOperation.copyWith(...)` or like so:`instanceOfScimPatchOperation.copyWith.fieldName(...)`.
  // ignore: library_private_types_in_public_api
  _$ScimPatchOperationCWProxy get copyWith =>
      _$ScimPatchOperationCWProxyImpl(this);
}

// **************************************************************************
// JsonSerializableGenerator
// **************************************************************************

ScimPatchOperation _$ScimPatchOperationFromJson(Map<String, dynamic> json) =>
    $checkedCreate('ScimPatchOperation', json, ($checkedConvert) {
      final val = ScimPatchOperation(
        op: $checkedConvert('op', (v) => v as String?),
        path: $checkedConvert('path', (v) => v as String?),
        value: $checkedConvert('value', (v) => v),
      );
      return val;
    });

Map<String, dynamic> _$ScimPatchOperationToJson(ScimPatchOperation instance) =>
    <String, dynamic>{
      'op': ?instance.op,
      'path': ?instance.path,
      'value': ?instance.value,
    };
