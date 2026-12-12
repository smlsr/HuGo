// GENERATED CODE - DO NOT MODIFY BY HAND

part of 'permission_pair.dart';

// **************************************************************************
// CopyWithGenerator
// **************************************************************************

abstract class _$PermissionPairCWProxy {
  PermissionPair obj(String obj);

  PermissionPair act(String act);

  /// This function **does support** nullification of nullable fields. All `null` values passed to `non-nullable` fields will be ignored. You can also use `PermissionPair(...).copyWith.fieldName(...)` to override fields one at a time with nullification support.
  ///
  /// Usage
  /// ```dart
  /// PermissionPair(...).copyWith(id: 12, name: "My name")
  /// ````
  PermissionPair call({String obj, String act});
}

/// Proxy class for `copyWith` functionality. This is a callable class and can be used as follows: `instanceOfPermissionPair.copyWith(...)`. Additionally contains functions for specific fields e.g. `instanceOfPermissionPair.copyWith.fieldName(...)`
class _$PermissionPairCWProxyImpl implements _$PermissionPairCWProxy {
  const _$PermissionPairCWProxyImpl(this._value);

  final PermissionPair _value;

  @override
  PermissionPair obj(String obj) => this(obj: obj);

  @override
  PermissionPair act(String act) => this(act: act);

  @override
  /// This function **does support** nullification of nullable fields. All `null` values passed to `non-nullable` fields will be ignored. You can also use `PermissionPair(...).copyWith.fieldName(...)` to override fields one at a time with nullification support.
  ///
  /// Usage
  /// ```dart
  /// PermissionPair(...).copyWith(id: 12, name: "My name")
  /// ````
  PermissionPair call({
    Object? obj = const $CopyWithPlaceholder(),
    Object? act = const $CopyWithPlaceholder(),
  }) {
    return PermissionPair(
      obj: obj == const $CopyWithPlaceholder()
          ? _value.obj
          // ignore: cast_nullable_to_non_nullable
          : obj as String,
      act: act == const $CopyWithPlaceholder()
          ? _value.act
          // ignore: cast_nullable_to_non_nullable
          : act as String,
    );
  }
}

extension $PermissionPairCopyWith on PermissionPair {
  /// Returns a callable class that can be used as follows: `instanceOfPermissionPair.copyWith(...)` or like so:`instanceOfPermissionPair.copyWith.fieldName(...)`.
  // ignore: library_private_types_in_public_api
  _$PermissionPairCWProxy get copyWith => _$PermissionPairCWProxyImpl(this);
}

// **************************************************************************
// JsonSerializableGenerator
// **************************************************************************

PermissionPair _$PermissionPairFromJson(Map<String, dynamic> json) =>
    $checkedCreate('PermissionPair', json, ($checkedConvert) {
      $checkKeys(json, requiredKeys: const ['obj', 'act']);
      final val = PermissionPair(
        obj: $checkedConvert('obj', (v) => v as String),
        act: $checkedConvert('act', (v) => v as String),
      );
      return val;
    });

Map<String, dynamic> _$PermissionPairToJson(PermissionPair instance) =>
    <String, dynamic>{'obj': instance.obj, 'act': instance.act};
