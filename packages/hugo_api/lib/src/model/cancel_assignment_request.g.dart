// GENERATED CODE - DO NOT MODIFY BY HAND

part of 'cancel_assignment_request.dart';

// **************************************************************************
// CopyWithGenerator
// **************************************************************************

abstract class _$CancelAssignmentRequestCWProxy {
  CancelAssignmentRequest reason(String? reason);

  /// This function **does support** nullification of nullable fields. All `null` values passed to `non-nullable` fields will be ignored. You can also use `CancelAssignmentRequest(...).copyWith.fieldName(...)` to override fields one at a time with nullification support.
  ///
  /// Usage
  /// ```dart
  /// CancelAssignmentRequest(...).copyWith(id: 12, name: "My name")
  /// ````
  CancelAssignmentRequest call({String? reason});
}

/// Proxy class for `copyWith` functionality. This is a callable class and can be used as follows: `instanceOfCancelAssignmentRequest.copyWith(...)`. Additionally contains functions for specific fields e.g. `instanceOfCancelAssignmentRequest.copyWith.fieldName(...)`
class _$CancelAssignmentRequestCWProxyImpl
    implements _$CancelAssignmentRequestCWProxy {
  const _$CancelAssignmentRequestCWProxyImpl(this._value);

  final CancelAssignmentRequest _value;

  @override
  CancelAssignmentRequest reason(String? reason) => this(reason: reason);

  @override
  /// This function **does support** nullification of nullable fields. All `null` values passed to `non-nullable` fields will be ignored. You can also use `CancelAssignmentRequest(...).copyWith.fieldName(...)` to override fields one at a time with nullification support.
  ///
  /// Usage
  /// ```dart
  /// CancelAssignmentRequest(...).copyWith(id: 12, name: "My name")
  /// ````
  CancelAssignmentRequest call({
    Object? reason = const $CopyWithPlaceholder(),
  }) {
    return CancelAssignmentRequest(
      reason: reason == const $CopyWithPlaceholder()
          ? _value.reason
          // ignore: cast_nullable_to_non_nullable
          : reason as String?,
    );
  }
}

extension $CancelAssignmentRequestCopyWith on CancelAssignmentRequest {
  /// Returns a callable class that can be used as follows: `instanceOfCancelAssignmentRequest.copyWith(...)` or like so:`instanceOfCancelAssignmentRequest.copyWith.fieldName(...)`.
  // ignore: library_private_types_in_public_api
  _$CancelAssignmentRequestCWProxy get copyWith =>
      _$CancelAssignmentRequestCWProxyImpl(this);
}

// **************************************************************************
// JsonSerializableGenerator
// **************************************************************************

CancelAssignmentRequest _$CancelAssignmentRequestFromJson(
  Map<String, dynamic> json,
) => $checkedCreate('CancelAssignmentRequest', json, ($checkedConvert) {
  final val = CancelAssignmentRequest(
    reason: $checkedConvert('reason', (v) => v as String?),
  );
  return val;
});

Map<String, dynamic> _$CancelAssignmentRequestToJson(
  CancelAssignmentRequest instance,
) => <String, dynamic>{'reason': ?instance.reason};
