// GENERATED CODE - DO NOT MODIFY BY HAND

part of 'showcase_step_authz.dart';

// **************************************************************************
// CopyWithGenerator
// **************************************************************************

abstract class _$ShowcaseStepAuthzCWProxy {
  ShowcaseStepAuthz obj(String obj);

  ShowcaseStepAuthz act(String act);

  /// This function **does support** nullification of nullable fields. All `null` values passed to `non-nullable` fields will be ignored. You can also use `ShowcaseStepAuthz(...).copyWith.fieldName(...)` to override fields one at a time with nullification support.
  ///
  /// Usage
  /// ```dart
  /// ShowcaseStepAuthz(...).copyWith(id: 12, name: "My name")
  /// ````
  ShowcaseStepAuthz call({String obj, String act});
}

/// Proxy class for `copyWith` functionality. This is a callable class and can be used as follows: `instanceOfShowcaseStepAuthz.copyWith(...)`. Additionally contains functions for specific fields e.g. `instanceOfShowcaseStepAuthz.copyWith.fieldName(...)`
class _$ShowcaseStepAuthzCWProxyImpl implements _$ShowcaseStepAuthzCWProxy {
  const _$ShowcaseStepAuthzCWProxyImpl(this._value);

  final ShowcaseStepAuthz _value;

  @override
  ShowcaseStepAuthz obj(String obj) => this(obj: obj);

  @override
  ShowcaseStepAuthz act(String act) => this(act: act);

  @override
  /// This function **does support** nullification of nullable fields. All `null` values passed to `non-nullable` fields will be ignored. You can also use `ShowcaseStepAuthz(...).copyWith.fieldName(...)` to override fields one at a time with nullification support.
  ///
  /// Usage
  /// ```dart
  /// ShowcaseStepAuthz(...).copyWith(id: 12, name: "My name")
  /// ````
  ShowcaseStepAuthz call({
    Object? obj = const $CopyWithPlaceholder(),
    Object? act = const $CopyWithPlaceholder(),
  }) {
    return ShowcaseStepAuthz(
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

extension $ShowcaseStepAuthzCopyWith on ShowcaseStepAuthz {
  /// Returns a callable class that can be used as follows: `instanceOfShowcaseStepAuthz.copyWith(...)` or like so:`instanceOfShowcaseStepAuthz.copyWith.fieldName(...)`.
  // ignore: library_private_types_in_public_api
  _$ShowcaseStepAuthzCWProxy get copyWith =>
      _$ShowcaseStepAuthzCWProxyImpl(this);
}

// **************************************************************************
// JsonSerializableGenerator
// **************************************************************************

ShowcaseStepAuthz _$ShowcaseStepAuthzFromJson(Map<String, dynamic> json) =>
    $checkedCreate('ShowcaseStepAuthz', json, ($checkedConvert) {
      $checkKeys(json, requiredKeys: const ['obj', 'act']);
      final val = ShowcaseStepAuthz(
        obj: $checkedConvert('obj', (v) => v as String),
        act: $checkedConvert('act', (v) => v as String),
      );
      return val;
    });

Map<String, dynamic> _$ShowcaseStepAuthzToJson(ShowcaseStepAuthz instance) =>
    <String, dynamic>{'obj': instance.obj, 'act': instance.act};
