//
// AUTO-GENERATED FILE, DO NOT MODIFY!
//

// ignore_for_file: unused_element
import 'package:copy_with_extension/copy_with_extension.dart';
import 'package:json_annotation/json_annotation.dart';

part 'reject_knowledge_proposal_request.g.dart';


@CopyWith()
@JsonSerializable(
  checked: true,
  createToJson: true,
  disallowUnrecognizedKeys: false,
  explicitToJson: true,
)
class RejectKnowledgeProposalRequest {
  /// Returns a new [RejectKnowledgeProposalRequest] instance.
  RejectKnowledgeProposalRequest({

    required  this.expectedRev,

     this.reason,
  });

          // minimum: 1
  @JsonKey(
    
    name: r'expected_rev',
    required: true,
    includeIfNull: false,
  )


  final int expectedRev;



  @JsonKey(
    
    name: r'reason',
    required: false,
    includeIfNull: false,
  )


  final String? reason;





    @override
    bool operator ==(Object other) => identical(this, other) || other is RejectKnowledgeProposalRequest &&
      other.expectedRev == expectedRev &&
      other.reason == reason;

    @override
    int get hashCode =>
        expectedRev.hashCode +
        reason.hashCode;

  factory RejectKnowledgeProposalRequest.fromJson(Map<String, dynamic> json) => _$RejectKnowledgeProposalRequestFromJson(json);

  Map<String, dynamic> toJson() => _$RejectKnowledgeProposalRequestToJson(this);

  @override
  String toString() {
    return toJson().toString();
  }

}

