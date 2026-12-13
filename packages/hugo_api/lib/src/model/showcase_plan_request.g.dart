// GENERATED CODE - DO NOT MODIFY BY HAND

part of 'showcase_plan_request.dart';

// **************************************************************************
// CopyWithGenerator
// **************************************************************************

abstract class _$ShowcasePlanRequestCWProxy {
  ShowcasePlanRequest variables(Map<String, Object?>? variables);

  /// This function **does support** nullification of nullable fields. All `null` values passed to `non-nullable` fields will be ignored. You can also use `ShowcasePlanRequest(...).copyWith.fieldName(...)` to override fields one at a time with nullification support.
  ///
  /// Usage
  /// ```dart
  /// ShowcasePlanRequest(...).copyWith(id: 12, name: "My name")
  /// ````
  ShowcasePlanRequest call({Map<String, Object?>? variables});
}

/// Proxy class for `copyWith` functionality. This is a callable class and can be used as follows: `instanceOfShowcasePlanRequest.copyWith(...)`. Additionally contains functions for specific fields e.g. `instanceOfShowcasePlanRequest.copyWith.fieldName(...)`
class _$ShowcasePlanRequestCWProxyImpl implements _$ShowcasePlanRequestCWProxy {
  const _$ShowcasePlanRequestCWProxyImpl(this._value);

  final ShowcasePlanRequest _value;

  @override
  ShowcasePlanRequest variables(Map<String, Object?>? variables) =>
      this(variables: variables);

  @override
  /// This function **does support** nullification of nullable fields. All `null` values passed to `non-nullable` fields will be ignored. You can also use `ShowcasePlanRequest(...).copyWith.fieldName(...)` to override fields one at a time with nullification support.
  ///
  /// Usage
  /// ```dart
  /// ShowcasePlanRequest(...).copyWith(id: 12, name: "My name")
  /// ````
  ShowcasePlanRequest call({Object? variables = const $CopyWithPlaceholder()}) {
    return ShowcasePlanRequest(
      variables: variables == const $CopyWithPlaceholder()
          ? _value.variables
          // ignore: cast_nullable_to_non_nullable
          : variables as Map<String, Object?>?,
    );
  }
}

extension $ShowcasePlanRequestCopyWith on ShowcasePlanRequest {
  /// Returns a callable class that can be used as follows: `instanceOfShowcasePlanRequest.copyWith(...)` or like so:`instanceOfShowcasePlanRequest.copyWith.fieldName(...)`.
  // ignore: library_private_types_in_public_api
  _$ShowcasePlanRequestCWProxy get copyWith =>
      _$ShowcasePlanRequestCWProxyImpl(this);
}

// **************************************************************************
// JsonSerializableGenerator
// **************************************************************************

ShowcasePlanRequest _$ShowcasePlanRequestFromJson(Map<String, dynamic> json) =>
    $checkedCreate('ShowcasePlanRequest', json, ($checkedConvert) {
      final val = ShowcasePlanRequest(
        variables: $checkedConvert(
          'variables',
          (v) => v as Map<String, dynamic>?,
        ),
      );
      return val;
    });

Map<String, dynamic> _$ShowcasePlanRequestToJson(
  ShowcasePlanRequest instance,
) => <String, dynamic>{'variables': ?instance.variables};
