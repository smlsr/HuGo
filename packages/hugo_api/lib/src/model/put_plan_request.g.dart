// GENERATED CODE - DO NOT MODIFY BY HAND

part of 'put_plan_request.dart';

// **************************************************************************
// CopyWithGenerator
// **************************************************************************

abstract class _$PutPlanRequestCWProxy {
  PutPlanRequest name(String? name);

  PutPlanRequest entitlements(Map<String, Object?>? entitlements);

  /// This function **does support** nullification of nullable fields. All `null` values passed to `non-nullable` fields will be ignored. You can also use `PutPlanRequest(...).copyWith.fieldName(...)` to override fields one at a time with nullification support.
  ///
  /// Usage
  /// ```dart
  /// PutPlanRequest(...).copyWith(id: 12, name: "My name")
  /// ````
  PutPlanRequest call({String? name, Map<String, Object?>? entitlements});
}

/// Proxy class for `copyWith` functionality. This is a callable class and can be used as follows: `instanceOfPutPlanRequest.copyWith(...)`. Additionally contains functions for specific fields e.g. `instanceOfPutPlanRequest.copyWith.fieldName(...)`
class _$PutPlanRequestCWProxyImpl implements _$PutPlanRequestCWProxy {
  const _$PutPlanRequestCWProxyImpl(this._value);

  final PutPlanRequest _value;

  @override
  PutPlanRequest name(String? name) => this(name: name);

  @override
  PutPlanRequest entitlements(Map<String, Object?>? entitlements) =>
      this(entitlements: entitlements);

  @override
  /// This function **does support** nullification of nullable fields. All `null` values passed to `non-nullable` fields will be ignored. You can also use `PutPlanRequest(...).copyWith.fieldName(...)` to override fields one at a time with nullification support.
  ///
  /// Usage
  /// ```dart
  /// PutPlanRequest(...).copyWith(id: 12, name: "My name")
  /// ````
  PutPlanRequest call({
    Object? name = const $CopyWithPlaceholder(),
    Object? entitlements = const $CopyWithPlaceholder(),
  }) {
    return PutPlanRequest(
      name: name == const $CopyWithPlaceholder()
          ? _value.name
          // ignore: cast_nullable_to_non_nullable
          : name as String?,
      entitlements: entitlements == const $CopyWithPlaceholder()
          ? _value.entitlements
          // ignore: cast_nullable_to_non_nullable
          : entitlements as Map<String, Object?>?,
    );
  }
}

extension $PutPlanRequestCopyWith on PutPlanRequest {
  /// Returns a callable class that can be used as follows: `instanceOfPutPlanRequest.copyWith(...)` or like so:`instanceOfPutPlanRequest.copyWith.fieldName(...)`.
  // ignore: library_private_types_in_public_api
  _$PutPlanRequestCWProxy get copyWith => _$PutPlanRequestCWProxyImpl(this);
}

// **************************************************************************
// JsonSerializableGenerator
// **************************************************************************

PutPlanRequest _$PutPlanRequestFromJson(Map<String, dynamic> json) =>
    $checkedCreate('PutPlanRequest', json, ($checkedConvert) {
      final val = PutPlanRequest(
        name: $checkedConvert('name', (v) => v as String?),
        entitlements: $checkedConvert(
          'entitlements',
          (v) => v as Map<String, dynamic>?,
        ),
      );
      return val;
    });

Map<String, dynamic> _$PutPlanRequestToJson(PutPlanRequest instance) =>
    <String, dynamic>{
      'name': ?instance.name,
      'entitlements': ?instance.entitlements,
    };
