// GENERATED CODE - DO NOT MODIFY BY HAND

part of 'approve_knowledge_proposal_request.dart';

// **************************************************************************
// CopyWithGenerator
// **************************************************************************

abstract class _$ApproveKnowledgeProposalRequestCWProxy {
  ApproveKnowledgeProposalRequest expectedRev(int expectedRev);

  /// This function **does support** nullification of nullable fields. All `null` values passed to `non-nullable` fields will be ignored. You can also use `ApproveKnowledgeProposalRequest(...).copyWith.fieldName(...)` to override fields one at a time with nullification support.
  ///
  /// Usage
  /// ```dart
  /// ApproveKnowledgeProposalRequest(...).copyWith(id: 12, name: "My name")
  /// ````
  ApproveKnowledgeProposalRequest call({int expectedRev});
}

/// Proxy class for `copyWith` functionality. This is a callable class and can be used as follows: `instanceOfApproveKnowledgeProposalRequest.copyWith(...)`. Additionally contains functions for specific fields e.g. `instanceOfApproveKnowledgeProposalRequest.copyWith.fieldName(...)`
class _$ApproveKnowledgeProposalRequestCWProxyImpl
    implements _$ApproveKnowledgeProposalRequestCWProxy {
  const _$ApproveKnowledgeProposalRequestCWProxyImpl(this._value);

  final ApproveKnowledgeProposalRequest _value;

  @override
  ApproveKnowledgeProposalRequest expectedRev(int expectedRev) =>
      this(expectedRev: expectedRev);

  @override
  /// This function **does support** nullification of nullable fields. All `null` values passed to `non-nullable` fields will be ignored. You can also use `ApproveKnowledgeProposalRequest(...).copyWith.fieldName(...)` to override fields one at a time with nullification support.
  ///
  /// Usage
  /// ```dart
  /// ApproveKnowledgeProposalRequest(...).copyWith(id: 12, name: "My name")
  /// ````
  ApproveKnowledgeProposalRequest call({
    Object? expectedRev = const $CopyWithPlaceholder(),
  }) {
    return ApproveKnowledgeProposalRequest(
      expectedRev: expectedRev == const $CopyWithPlaceholder()
          ? _value.expectedRev
          // ignore: cast_nullable_to_non_nullable
          : expectedRev as int,
    );
  }
}

extension $ApproveKnowledgeProposalRequestCopyWith
    on ApproveKnowledgeProposalRequest {
  /// Returns a callable class that can be used as follows: `instanceOfApproveKnowledgeProposalRequest.copyWith(...)` or like so:`instanceOfApproveKnowledgeProposalRequest.copyWith.fieldName(...)`.
  // ignore: library_private_types_in_public_api
  _$ApproveKnowledgeProposalRequestCWProxy get copyWith =>
      _$ApproveKnowledgeProposalRequestCWProxyImpl(this);
}

// **************************************************************************
// JsonSerializableGenerator
// **************************************************************************

ApproveKnowledgeProposalRequest _$ApproveKnowledgeProposalRequestFromJson(
  Map<String, dynamic> json,
) => $checkedCreate(
  'ApproveKnowledgeProposalRequest',
  json,
  ($checkedConvert) {
    $checkKeys(json, requiredKeys: const ['expected_rev']);
    final val = ApproveKnowledgeProposalRequest(
      expectedRev: $checkedConvert('expected_rev', (v) => (v as num).toInt()),
    );
    return val;
  },
  fieldKeyMap: const {'expectedRev': 'expected_rev'},
);

Map<String, dynamic> _$ApproveKnowledgeProposalRequestToJson(
  ApproveKnowledgeProposalRequest instance,
) => <String, dynamic>{'expected_rev': instance.expectedRev};
