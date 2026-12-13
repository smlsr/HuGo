// GENERATED CODE - DO NOT MODIFY BY HAND

part of 'showcase_plan_step.dart';

// **************************************************************************
// CopyWithGenerator
// **************************************************************************

abstract class _$ShowcasePlanStepCWProxy {
  ShowcasePlanStep key(String key);

  ShowcasePlanStep operation(ShowcasePlanStepOperationEnum operation);

  ShowcasePlanStep method(String method);

  ShowcasePlanStep path(String path);

  ShowcasePlanStep pathParams(Map<String, String>? pathParams);

  ShowcasePlanStep body(Map<String, Object?> body);

  ShowcasePlanStep binds(String? binds);

  ShowcasePlanStep requires(List<String>? requires);

  ShowcasePlanStep authz(ShowcaseStepAuthz authz);

  /// This function **does support** nullification of nullable fields. All `null` values passed to `non-nullable` fields will be ignored. You can also use `ShowcasePlanStep(...).copyWith.fieldName(...)` to override fields one at a time with nullification support.
  ///
  /// Usage
  /// ```dart
  /// ShowcasePlanStep(...).copyWith(id: 12, name: "My name")
  /// ````
  ShowcasePlanStep call({
    String key,
    ShowcasePlanStepOperationEnum operation,
    String method,
    String path,
    Map<String, String>? pathParams,
    Map<String, Object?> body,
    String? binds,
    List<String>? requires,
    ShowcaseStepAuthz authz,
  });
}

/// Proxy class for `copyWith` functionality. This is a callable class and can be used as follows: `instanceOfShowcasePlanStep.copyWith(...)`. Additionally contains functions for specific fields e.g. `instanceOfShowcasePlanStep.copyWith.fieldName(...)`
class _$ShowcasePlanStepCWProxyImpl implements _$ShowcasePlanStepCWProxy {
  const _$ShowcasePlanStepCWProxyImpl(this._value);

  final ShowcasePlanStep _value;

  @override
  ShowcasePlanStep key(String key) => this(key: key);

  @override
  ShowcasePlanStep operation(ShowcasePlanStepOperationEnum operation) =>
      this(operation: operation);

  @override
  ShowcasePlanStep method(String method) => this(method: method);

  @override
  ShowcasePlanStep path(String path) => this(path: path);

  @override
  ShowcasePlanStep pathParams(Map<String, String>? pathParams) =>
      this(pathParams: pathParams);

  @override
  ShowcasePlanStep body(Map<String, Object?> body) => this(body: body);

  @override
  ShowcasePlanStep binds(String? binds) => this(binds: binds);

  @override
  ShowcasePlanStep requires(List<String>? requires) => this(requires: requires);

  @override
  ShowcasePlanStep authz(ShowcaseStepAuthz authz) => this(authz: authz);

  @override
  /// This function **does support** nullification of nullable fields. All `null` values passed to `non-nullable` fields will be ignored. You can also use `ShowcasePlanStep(...).copyWith.fieldName(...)` to override fields one at a time with nullification support.
  ///
  /// Usage
  /// ```dart
  /// ShowcasePlanStep(...).copyWith(id: 12, name: "My name")
  /// ````
  ShowcasePlanStep call({
    Object? key = const $CopyWithPlaceholder(),
    Object? operation = const $CopyWithPlaceholder(),
    Object? method = const $CopyWithPlaceholder(),
    Object? path = const $CopyWithPlaceholder(),
    Object? pathParams = const $CopyWithPlaceholder(),
    Object? body = const $CopyWithPlaceholder(),
    Object? binds = const $CopyWithPlaceholder(),
    Object? requires = const $CopyWithPlaceholder(),
    Object? authz = const $CopyWithPlaceholder(),
  }) {
    return ShowcasePlanStep(
      key: key == const $CopyWithPlaceholder()
          ? _value.key
          // ignore: cast_nullable_to_non_nullable
          : key as String,
      operation: operation == const $CopyWithPlaceholder()
          ? _value.operation
          // ignore: cast_nullable_to_non_nullable
          : operation as ShowcasePlanStepOperationEnum,
      method: method == const $CopyWithPlaceholder()
          ? _value.method
          // ignore: cast_nullable_to_non_nullable
          : method as String,
      path: path == const $CopyWithPlaceholder()
          ? _value.path
          // ignore: cast_nullable_to_non_nullable
          : path as String,
      pathParams: pathParams == const $CopyWithPlaceholder()
          ? _value.pathParams
          // ignore: cast_nullable_to_non_nullable
          : pathParams as Map<String, String>?,
      body: body == const $CopyWithPlaceholder()
          ? _value.body
          // ignore: cast_nullable_to_non_nullable
          : body as Map<String, Object?>,
      binds: binds == const $CopyWithPlaceholder()
          ? _value.binds
          // ignore: cast_nullable_to_non_nullable
          : binds as String?,
      requires: requires == const $CopyWithPlaceholder()
          ? _value.requires
          // ignore: cast_nullable_to_non_nullable
          : requires as List<String>?,
      authz: authz == const $CopyWithPlaceholder()
          ? _value.authz
          // ignore: cast_nullable_to_non_nullable
          : authz as ShowcaseStepAuthz,
    );
  }
}

extension $ShowcasePlanStepCopyWith on ShowcasePlanStep {
  /// Returns a callable class that can be used as follows: `instanceOfShowcasePlanStep.copyWith(...)` or like so:`instanceOfShowcasePlanStep.copyWith.fieldName(...)`.
  // ignore: library_private_types_in_public_api
  _$ShowcasePlanStepCWProxy get copyWith => _$ShowcasePlanStepCWProxyImpl(this);
}

// **************************************************************************
// JsonSerializableGenerator
// **************************************************************************

ShowcasePlanStep _$ShowcasePlanStepFromJson(
  Map<String, dynamic> json,
) => $checkedCreate('ShowcasePlanStep', json, ($checkedConvert) {
  $checkKeys(
    json,
    requiredKeys: const ['key', 'operation', 'method', 'path', 'body', 'authz'],
  );
  final val = ShowcasePlanStep(
    key: $checkedConvert('key', (v) => v as String),
    operation: $checkedConvert(
      'operation',
      (v) => $enumDecode(_$ShowcasePlanStepOperationEnumEnumMap, v),
    ),
    method: $checkedConvert('method', (v) => v as String),
    path: $checkedConvert('path', (v) => v as String),
    pathParams: $checkedConvert(
      'path_params',
      (v) =>
          (v as Map<String, dynamic>?)?.map((k, e) => MapEntry(k, e as String)),
    ),
    body: $checkedConvert('body', (v) => v as Map<String, dynamic>),
    binds: $checkedConvert('binds', (v) => v as String?),
    requires: $checkedConvert(
      'requires',
      (v) => (v as List<dynamic>?)?.map((e) => e as String).toList(),
    ),
    authz: $checkedConvert(
      'authz',
      (v) => ShowcaseStepAuthz.fromJson(v as Map<String, dynamic>),
    ),
  );
  return val;
}, fieldKeyMap: const {'pathParams': 'path_params'});

Map<String, dynamic> _$ShowcasePlanStepToJson(ShowcasePlanStep instance) =>
    <String, dynamic>{
      'key': instance.key,
      'operation': _$ShowcasePlanStepOperationEnumEnumMap[instance.operation]!,
      'method': instance.method,
      'path': instance.path,
      'path_params': ?instance.pathParams,
      'body': instance.body,
      'binds': ?instance.binds,
      'requires': ?instance.requires,
      'authz': instance.authz.toJson(),
    };

const _$ShowcasePlanStepOperationEnumEnumMap = {
  ShowcasePlanStepOperationEnum.importBot: 'importBot',
  ShowcasePlanStepOperationEnum.createChannel: 'createChannel',
  ShowcasePlanStepOperationEnum.createRoutine: 'createRoutine',
  ShowcasePlanStepOperationEnum.putPolicyRules: 'putPolicyRules',
};
