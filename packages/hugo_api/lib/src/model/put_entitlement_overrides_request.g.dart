// GENERATED CODE - DO NOT MODIFY BY HAND

part of 'put_entitlement_overrides_request.dart';

// **************************************************************************
// CopyWithGenerator
// **************************************************************************

abstract class _$PutEntitlementOverridesRequestCWProxy {
  PutEntitlementOverridesRequest reason(String? reason);

  PutEntitlementOverridesRequest overrides(Map<String, Object?>? overrides);

  PutEntitlementOverridesRequest clear(List<String>? clear);

  PutEntitlementOverridesRequest memberAllocations(
    List<MemberAllocation>? memberAllocations,
  );

  /// This function **does support** nullification of nullable fields. All `null` values passed to `non-nullable` fields will be ignored. You can also use `PutEntitlementOverridesRequest(...).copyWith.fieldName(...)` to override fields one at a time with nullification support.
  ///
  /// Usage
  /// ```dart
  /// PutEntitlementOverridesRequest(...).copyWith(id: 12, name: "My name")
  /// ````
  PutEntitlementOverridesRequest call({
    String? reason,
    Map<String, Object?>? overrides,
    List<String>? clear,
    List<MemberAllocation>? memberAllocations,
  });
}

/// Proxy class for `copyWith` functionality. This is a callable class and can be used as follows: `instanceOfPutEntitlementOverridesRequest.copyWith(...)`. Additionally contains functions for specific fields e.g. `instanceOfPutEntitlementOverridesRequest.copyWith.fieldName(...)`
class _$PutEntitlementOverridesRequestCWProxyImpl
    implements _$PutEntitlementOverridesRequestCWProxy {
  const _$PutEntitlementOverridesRequestCWProxyImpl(this._value);

  final PutEntitlementOverridesRequest _value;

  @override
  PutEntitlementOverridesRequest reason(String? reason) => this(reason: reason);

  @override
  PutEntitlementOverridesRequest overrides(Map<String, Object?>? overrides) =>
      this(overrides: overrides);

  @override
  PutEntitlementOverridesRequest clear(List<String>? clear) =>
      this(clear: clear);

  @override
  PutEntitlementOverridesRequest memberAllocations(
    List<MemberAllocation>? memberAllocations,
  ) => this(memberAllocations: memberAllocations);

  @override
  /// This function **does support** nullification of nullable fields. All `null` values passed to `non-nullable` fields will be ignored. You can also use `PutEntitlementOverridesRequest(...).copyWith.fieldName(...)` to override fields one at a time with nullification support.
  ///
  /// Usage
  /// ```dart
  /// PutEntitlementOverridesRequest(...).copyWith(id: 12, name: "My name")
  /// ````
  PutEntitlementOverridesRequest call({
    Object? reason = const $CopyWithPlaceholder(),
    Object? overrides = const $CopyWithPlaceholder(),
    Object? clear = const $CopyWithPlaceholder(),
    Object? memberAllocations = const $CopyWithPlaceholder(),
  }) {
    return PutEntitlementOverridesRequest(
      reason: reason == const $CopyWithPlaceholder()
          ? _value.reason
          // ignore: cast_nullable_to_non_nullable
          : reason as String?,
      overrides: overrides == const $CopyWithPlaceholder()
          ? _value.overrides
          // ignore: cast_nullable_to_non_nullable
          : overrides as Map<String, Object?>?,
      clear: clear == const $CopyWithPlaceholder()
          ? _value.clear
          // ignore: cast_nullable_to_non_nullable
          : clear as List<String>?,
      memberAllocations: memberAllocations == const $CopyWithPlaceholder()
          ? _value.memberAllocations
          // ignore: cast_nullable_to_non_nullable
          : memberAllocations as List<MemberAllocation>?,
    );
  }
}

extension $PutEntitlementOverridesRequestCopyWith
    on PutEntitlementOverridesRequest {
  /// Returns a callable class that can be used as follows: `instanceOfPutEntitlementOverridesRequest.copyWith(...)` or like so:`instanceOfPutEntitlementOverridesRequest.copyWith.fieldName(...)`.
  // ignore: library_private_types_in_public_api
  _$PutEntitlementOverridesRequestCWProxy get copyWith =>
      _$PutEntitlementOverridesRequestCWProxyImpl(this);
}

// **************************************************************************
// JsonSerializableGenerator
// **************************************************************************

PutEntitlementOverridesRequest _$PutEntitlementOverridesRequestFromJson(
  Map<String, dynamic> json,
) => $checkedCreate(
  'PutEntitlementOverridesRequest',
  json,
  ($checkedConvert) {
    final val = PutEntitlementOverridesRequest(
      reason: $checkedConvert('reason', (v) => v as String?),
      overrides: $checkedConvert(
        'overrides',
        (v) => v as Map<String, dynamic>?,
      ),
      clear: $checkedConvert(
        'clear',
        (v) => (v as List<dynamic>?)?.map((e) => e as String).toList(),
      ),
      memberAllocations: $checkedConvert(
        'member_allocations',
        (v) => (v as List<dynamic>?)
            ?.map((e) => MemberAllocation.fromJson(e as Map<String, dynamic>))
            .toList(),
      ),
    );
    return val;
  },
  fieldKeyMap: const {'memberAllocations': 'member_allocations'},
);

Map<String, dynamic> _$PutEntitlementOverridesRequestToJson(
  PutEntitlementOverridesRequest instance,
) => <String, dynamic>{
  'reason': ?instance.reason,
  'overrides': ?instance.overrides,
  'clear': ?instance.clear,
  'member_allocations': ?instance.memberAllocations
      ?.map((e) => e.toJson())
      .toList(),
};
