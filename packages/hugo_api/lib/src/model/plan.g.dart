// GENERATED CODE - DO NOT MODIFY BY HAND

part of 'plan.dart';

// **************************************************************************
// CopyWithGenerator
// **************************************************************************

abstract class _$PlanCWProxy {
  Plan id(String id);

  Plan name(String name);

  Plan entitlements(Map<String, Object?> entitlements);

  /// This function **does support** nullification of nullable fields. All `null` values passed to `non-nullable` fields will be ignored. You can also use `Plan(...).copyWith.fieldName(...)` to override fields one at a time with nullification support.
  ///
  /// Usage
  /// ```dart
  /// Plan(...).copyWith(id: 12, name: "My name")
  /// ````
  Plan call({String id, String name, Map<String, Object?> entitlements});
}

/// Proxy class for `copyWith` functionality. This is a callable class and can be used as follows: `instanceOfPlan.copyWith(...)`. Additionally contains functions for specific fields e.g. `instanceOfPlan.copyWith.fieldName(...)`
class _$PlanCWProxyImpl implements _$PlanCWProxy {
  const _$PlanCWProxyImpl(this._value);

  final Plan _value;

  @override
  Plan id(String id) => this(id: id);

  @override
  Plan name(String name) => this(name: name);

  @override
  Plan entitlements(Map<String, Object?> entitlements) =>
      this(entitlements: entitlements);

  @override
  /// This function **does support** nullification of nullable fields. All `null` values passed to `non-nullable` fields will be ignored. You can also use `Plan(...).copyWith.fieldName(...)` to override fields one at a time with nullification support.
  ///
  /// Usage
  /// ```dart
  /// Plan(...).copyWith(id: 12, name: "My name")
  /// ````
  Plan call({
    Object? id = const $CopyWithPlaceholder(),
    Object? name = const $CopyWithPlaceholder(),
    Object? entitlements = const $CopyWithPlaceholder(),
  }) {
    return Plan(
      id: id == const $CopyWithPlaceholder()
          ? _value.id
          // ignore: cast_nullable_to_non_nullable
          : id as String,
      name: name == const $CopyWithPlaceholder()
          ? _value.name
          // ignore: cast_nullable_to_non_nullable
          : name as String,
      entitlements: entitlements == const $CopyWithPlaceholder()
          ? _value.entitlements
          // ignore: cast_nullable_to_non_nullable
          : entitlements as Map<String, Object?>,
    );
  }
}

extension $PlanCopyWith on Plan {
  /// Returns a callable class that can be used as follows: `instanceOfPlan.copyWith(...)` or like so:`instanceOfPlan.copyWith.fieldName(...)`.
  // ignore: library_private_types_in_public_api
  _$PlanCWProxy get copyWith => _$PlanCWProxyImpl(this);
}

// **************************************************************************
// JsonSerializableGenerator
// **************************************************************************

Plan _$PlanFromJson(Map<String, dynamic> json) =>
    $checkedCreate('Plan', json, ($checkedConvert) {
      $checkKeys(json, requiredKeys: const ['id', 'name', 'entitlements']);
      final val = Plan(
        id: $checkedConvert('id', (v) => v as String),
        name: $checkedConvert('name', (v) => v as String),
        entitlements: $checkedConvert(
          'entitlements',
          (v) => v as Map<String, dynamic>,
        ),
      );
      return val;
    });

Map<String, dynamic> _$PlanToJson(Plan instance) => <String, dynamic>{
  'id': instance.id,
  'name': instance.name,
  'entitlements': instance.entitlements,
};
