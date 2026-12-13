// GENERATED CODE - DO NOT MODIFY BY HAND

part of 'reject_knowledge_proposal_request.dart';

// **************************************************************************
// CopyWithGenerator
// **************************************************************************

abstract class _$RejectKnowledgeProposalRequestCWProxy {
  RejectKnowledgeProposalRequest expectedRev(int expectedRev);

  RejectKnowledgeProposalRequest reason(String? reason);

  /// This function **does support** nullification of nullable fields. All `null` values passed to `non-nullable` fields will be ignored. You can also use `RejectKnowledgeProposalRequest(...).copyWith.fieldName(...)` to override fields one at a time with nullification support.
  ///
  /// Usage
  /// ```dart
  /// RejectKnowledgeProposalRequest(...).copyWith(id: 12, name: "My name")
  /// ````
  RejectKnowledgeProposalRequest call({int expectedRev, String? reason});
}

/// Proxy class for `copyWith` functionality. This is a callable class and can be used as follows: `instanceOfRejectKnowledgeProposalRequest.copyWith(...)`. Additionally contains functions for specific fields e.g. `instanceOfRejectKnowledgeProposalRequest.copyWith.fieldName(...)`
class _$RejectKnowledgeProposalRequestCWProxyImpl
    implements _$RejectKnowledgeProposalRequestCWProxy {
  const _$RejectKnowledgeProposalRequestCWProxyImpl(this._value);

  final RejectKnowledgeProposalRequest _value;

  @override
  RejectKnowledgeProposalRequest expectedRev(int expectedRev) =>
      this(expectedRev: expectedRev);

  @override
  RejectKnowledgeProposalRequest reason(String? reason) => this(reason: reason);

  @override
  /// This function **does support** nullification of nullable fields. All `null` values passed to `non-nullable` fields will be ignored. You can also use `RejectKnowledgeProposalRequest(...).copyWith.fieldName(...)` to override fields one at a time with nullification support.
  ///
  /// Usage
  /// ```dart
  /// RejectKnowledgeProposalRequest(...).copyWith(id: 12, name: "My name")
  /// ````
  RejectKnowledgeProposalRequest call({
    Object? expectedRev = const $CopyWithPlaceholder(),
    Object? reason = const $CopyWithPlaceholder(),
  }) {
    return RejectKnowledgeProposalRequest(
      expectedRev: expectedRev == const $CopyWithPlaceholder()
          ? _value.expectedRev
          // ignore: cast_nullable_to_non_nullable
          : expectedRev as int,
      reason: reason == const $CopyWithPlaceholder()
          ? _value.reason
          // ignore: cast_nullable_to_non_nullable
          : reason as String?,
    );
  }
}

extension $RejectKnowledgeProposalRequestCopyWith
    on RejectKnowledgeProposalRequest {
  /// Returns a callable class that can be used as follows: `instanceOfRejectKnowledgeProposalRequest.copyWith(...)` or like so:`instanceOfRejectKnowledgeProposalRequest.copyWith.fieldName(...)`.
  // ignore: library_private_types_in_public_api
  _$RejectKnowledgeProposalRequestCWProxy get copyWith =>
      _$RejectKnowledgeProposalRequestCWProxyImpl(this);
}

// **************************************************************************
// JsonSerializableGenerator
// **************************************************************************

RejectKnowledgeProposalRequest _$RejectKnowledgeProposalRequestFromJson(
  Map<String, dynamic> json,
) => $checkedCreate(
  'RejectKnowledgeProposalRequest',
  json,
  ($checkedConvert) {
    $checkKeys(json, requiredKeys: const ['expected_rev']);
    final val = RejectKnowledgeProposalRequest(
      expectedRev: $checkedConvert('expected_rev', (v) => (v as num).toInt()),
      reason: $checkedConvert('reason', (v) => v as String?),
    );
    return val;
  },
  fieldKeyMap: const {'expectedRev': 'expected_rev'},
);

Map<String, dynamic> _$RejectKnowledgeProposalRequestToJson(
  RejectKnowledgeProposalRequest instance,
) => <String, dynamic>{
  'expected_rev': instance.expectedRev,
  'reason': ?instance.reason,
};
