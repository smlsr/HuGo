// GENERATED CODE - DO NOT MODIFY BY HAND

part of 'reauth_request_approve_request.dart';

// **************************************************************************
// CopyWithGenerator
// **************************************************************************

abstract class _$ReauthRequestApproveRequestCWProxy {
  ReauthRequestApproveRequest decision(ReauthDecision decision);

  ReauthRequestApproveRequest reason(String? reason);

  /// This function **does support** nullification of nullable fields. All `null` values passed to `non-nullable` fields will be ignored. You can also use `ReauthRequestApproveRequest(...).copyWith.fieldName(...)` to override fields one at a time with nullification support.
  ///
  /// Usage
  /// ```dart
  /// ReauthRequestApproveRequest(...).copyWith(id: 12, name: "My name")
  /// ````
  ReauthRequestApproveRequest call({ReauthDecision decision, String? reason});
}

/// Proxy class for `copyWith` functionality. This is a callable class and can be used as follows: `instanceOfReauthRequestApproveRequest.copyWith(...)`. Additionally contains functions for specific fields e.g. `instanceOfReauthRequestApproveRequest.copyWith.fieldName(...)`
class _$ReauthRequestApproveRequestCWProxyImpl
    implements _$ReauthRequestApproveRequestCWProxy {
  const _$ReauthRequestApproveRequestCWProxyImpl(this._value);

  final ReauthRequestApproveRequest _value;

  @override
  ReauthRequestApproveRequest decision(ReauthDecision decision) =>
      this(decision: decision);

  @override
  ReauthRequestApproveRequest reason(String? reason) => this(reason: reason);

  @override
  /// This function **does support** nullification of nullable fields. All `null` values passed to `non-nullable` fields will be ignored. You can also use `ReauthRequestApproveRequest(...).copyWith.fieldName(...)` to override fields one at a time with nullification support.
  ///
  /// Usage
  /// ```dart
  /// ReauthRequestApproveRequest(...).copyWith(id: 12, name: "My name")
  /// ````
  ReauthRequestApproveRequest call({
    Object? decision = const $CopyWithPlaceholder(),
    Object? reason = const $CopyWithPlaceholder(),
  }) {
    return ReauthRequestApproveRequest(
      decision: decision == const $CopyWithPlaceholder()
          ? _value.decision
          // ignore: cast_nullable_to_non_nullable
          : decision as ReauthDecision,
      reason: reason == const $CopyWithPlaceholder()
          ? _value.reason
          // ignore: cast_nullable_to_non_nullable
          : reason as String?,
    );
  }
}

extension $ReauthRequestApproveRequestCopyWith on ReauthRequestApproveRequest {
  /// Returns a callable class that can be used as follows: `instanceOfReauthRequestApproveRequest.copyWith(...)` or like so:`instanceOfReauthRequestApproveRequest.copyWith.fieldName(...)`.
  // ignore: library_private_types_in_public_api
  _$ReauthRequestApproveRequestCWProxy get copyWith =>
      _$ReauthRequestApproveRequestCWProxyImpl(this);
}

// **************************************************************************
// JsonSerializableGenerator
// **************************************************************************

ReauthRequestApproveRequest _$ReauthRequestApproveRequestFromJson(
  Map<String, dynamic> json,
) => $checkedCreate('ReauthRequestApproveRequest', json, ($checkedConvert) {
  $checkKeys(json, requiredKeys: const ['decision']);
  final val = ReauthRequestApproveRequest(
    decision: $checkedConvert(
      'decision',
      (v) => $enumDecode(_$ReauthDecisionEnumMap, v),
    ),
    reason: $checkedConvert('reason', (v) => v as String?),
  );
  return val;
});

Map<String, dynamic> _$ReauthRequestApproveRequestToJson(
  ReauthRequestApproveRequest instance,
) => <String, dynamic>{
  'decision': _$ReauthDecisionEnumMap[instance.decision]!,
  'reason': ?instance.reason,
};

const _$ReauthDecisionEnumMap = {
  ReauthDecision.ReauthDecisionApprove: 'approve',
  ReauthDecision.ReauthDecisionDeny: 'deny',
};
