// GENERATED CODE - DO NOT MODIFY BY HAND

part of 'scim_patch_op.dart';

// **************************************************************************
// CopyWithGenerator
// **************************************************************************

abstract class _$ScimPatchOpCWProxy {
  ScimPatchOp schemas(List<String>? schemas);

  ScimPatchOp operations(List<ScimPatchOperation>? operations);

  /// This function **does support** nullification of nullable fields. All `null` values passed to `non-nullable` fields will be ignored. You can also use `ScimPatchOp(...).copyWith.fieldName(...)` to override fields one at a time with nullification support.
  ///
  /// Usage
  /// ```dart
  /// ScimPatchOp(...).copyWith(id: 12, name: "My name")
  /// ````
  ScimPatchOp call({
    List<String>? schemas,
    List<ScimPatchOperation>? operations,
  });
}

/// Proxy class for `copyWith` functionality. This is a callable class and can be used as follows: `instanceOfScimPatchOp.copyWith(...)`. Additionally contains functions for specific fields e.g. `instanceOfScimPatchOp.copyWith.fieldName(...)`
class _$ScimPatchOpCWProxyImpl implements _$ScimPatchOpCWProxy {
  const _$ScimPatchOpCWProxyImpl(this._value);

  final ScimPatchOp _value;

  @override
  ScimPatchOp schemas(List<String>? schemas) => this(schemas: schemas);

  @override
  ScimPatchOp operations(List<ScimPatchOperation>? operations) =>
      this(operations: operations);

  @override
  /// This function **does support** nullification of nullable fields. All `null` values passed to `non-nullable` fields will be ignored. You can also use `ScimPatchOp(...).copyWith.fieldName(...)` to override fields one at a time with nullification support.
  ///
  /// Usage
  /// ```dart
  /// ScimPatchOp(...).copyWith(id: 12, name: "My name")
  /// ````
  ScimPatchOp call({
    Object? schemas = const $CopyWithPlaceholder(),
    Object? operations = const $CopyWithPlaceholder(),
  }) {
    return ScimPatchOp(
      schemas: schemas == const $CopyWithPlaceholder()
          ? _value.schemas
          // ignore: cast_nullable_to_non_nullable
          : schemas as List<String>?,
      operations: operations == const $CopyWithPlaceholder()
          ? _value.operations
          // ignore: cast_nullable_to_non_nullable
          : operations as List<ScimPatchOperation>?,
    );
  }
}

extension $ScimPatchOpCopyWith on ScimPatchOp {
  /// Returns a callable class that can be used as follows: `instanceOfScimPatchOp.copyWith(...)` or like so:`instanceOfScimPatchOp.copyWith.fieldName(...)`.
  // ignore: library_private_types_in_public_api
  _$ScimPatchOpCWProxy get copyWith => _$ScimPatchOpCWProxyImpl(this);
}

// **************************************************************************
// JsonSerializableGenerator
// **************************************************************************

ScimPatchOp _$ScimPatchOpFromJson(Map<String, dynamic> json) => $checkedCreate(
  'ScimPatchOp',
  json,
  ($checkedConvert) {
    final val = ScimPatchOp(
      schemas: $checkedConvert(
        'schemas',
        (v) => (v as List<dynamic>?)?.map((e) => e as String).toList(),
      ),
      operations: $checkedConvert(
        'Operations',
        (v) => (v as List<dynamic>?)
            ?.map((e) => ScimPatchOperation.fromJson(e as Map<String, dynamic>))
            .toList(),
      ),
    );
    return val;
  },
  fieldKeyMap: const {'operations': 'Operations'},
);

Map<String, dynamic> _$ScimPatchOpToJson(ScimPatchOp instance) =>
    <String, dynamic>{
      'schemas': ?instance.schemas,
      'Operations': ?instance.operations?.map((e) => e.toJson()).toList(),
    };
