// GENERATED CODE - DO NOT MODIFY BY HAND

part of 'scim_error.dart';

// **************************************************************************
// CopyWithGenerator
// **************************************************************************

abstract class _$ScimErrorCWProxy {
  ScimError schemas(List<String> schemas);

  ScimError status(String status);

  ScimError scimType(String? scimType);

  ScimError detail(String? detail);

  /// This function **does support** nullification of nullable fields. All `null` values passed to `non-nullable` fields will be ignored. You can also use `ScimError(...).copyWith.fieldName(...)` to override fields one at a time with nullification support.
  ///
  /// Usage
  /// ```dart
  /// ScimError(...).copyWith(id: 12, name: "My name")
  /// ````
  ScimError call({
    List<String> schemas,
    String status,
    String? scimType,
    String? detail,
  });
}

/// Proxy class for `copyWith` functionality. This is a callable class and can be used as follows: `instanceOfScimError.copyWith(...)`. Additionally contains functions for specific fields e.g. `instanceOfScimError.copyWith.fieldName(...)`
class _$ScimErrorCWProxyImpl implements _$ScimErrorCWProxy {
  const _$ScimErrorCWProxyImpl(this._value);

  final ScimError _value;

  @override
  ScimError schemas(List<String> schemas) => this(schemas: schemas);

  @override
  ScimError status(String status) => this(status: status);

  @override
  ScimError scimType(String? scimType) => this(scimType: scimType);

  @override
  ScimError detail(String? detail) => this(detail: detail);

  @override
  /// This function **does support** nullification of nullable fields. All `null` values passed to `non-nullable` fields will be ignored. You can also use `ScimError(...).copyWith.fieldName(...)` to override fields one at a time with nullification support.
  ///
  /// Usage
  /// ```dart
  /// ScimError(...).copyWith(id: 12, name: "My name")
  /// ````
  ScimError call({
    Object? schemas = const $CopyWithPlaceholder(),
    Object? status = const $CopyWithPlaceholder(),
    Object? scimType = const $CopyWithPlaceholder(),
    Object? detail = const $CopyWithPlaceholder(),
  }) {
    return ScimError(
      schemas: schemas == const $CopyWithPlaceholder()
          ? _value.schemas
          // ignore: cast_nullable_to_non_nullable
          : schemas as List<String>,
      status: status == const $CopyWithPlaceholder()
          ? _value.status
          // ignore: cast_nullable_to_non_nullable
          : status as String,
      scimType: scimType == const $CopyWithPlaceholder()
          ? _value.scimType
          // ignore: cast_nullable_to_non_nullable
          : scimType as String?,
      detail: detail == const $CopyWithPlaceholder()
          ? _value.detail
          // ignore: cast_nullable_to_non_nullable
          : detail as String?,
    );
  }
}

extension $ScimErrorCopyWith on ScimError {
  /// Returns a callable class that can be used as follows: `instanceOfScimError.copyWith(...)` or like so:`instanceOfScimError.copyWith.fieldName(...)`.
  // ignore: library_private_types_in_public_api
  _$ScimErrorCWProxy get copyWith => _$ScimErrorCWProxyImpl(this);
}

// **************************************************************************
// JsonSerializableGenerator
// **************************************************************************

ScimError _$ScimErrorFromJson(Map<String, dynamic> json) =>
    $checkedCreate('ScimError', json, ($checkedConvert) {
      $checkKeys(json, requiredKeys: const ['schemas', 'status']);
      final val = ScimError(
        schemas: $checkedConvert(
          'schemas',
          (v) => (v as List<dynamic>).map((e) => e as String).toList(),
        ),
        status: $checkedConvert('status', (v) => v as String),
        scimType: $checkedConvert('scimType', (v) => v as String?),
        detail: $checkedConvert('detail', (v) => v as String?),
      );
      return val;
    });

Map<String, dynamic> _$ScimErrorToJson(ScimError instance) => <String, dynamic>{
  'schemas': instance.schemas,
  'status': instance.status,
  'scimType': ?instance.scimType,
  'detail': ?instance.detail,
};
